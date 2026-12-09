// Server assembly: the Deps wiring, the mTLS grpc.Server construction
// (a self-renewing server certificate from the internal CA, served with
// the CA; client certificates verified whenever presented and required by
// the interceptor for every method but Enroll) and the in-process
// job→token registry RunEvents binds a stream to the claim that created it.
package grpcsrv

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"

	"github.com/noixdev/pulsix/internal/agents"
	"github.com/noixdev/pulsix/internal/ca"
	"github.com/noixdev/pulsix/internal/clientip"
	"github.com/noixdev/pulsix/internal/pb/agentpb"
	"github.com/noixdev/pulsix/internal/pb/workerpb"
	"github.com/noixdev/pulsix/internal/versioncompat"
	"github.com/noixdev/pulsix/internal/workers"
)

// DefaultCancelPollInterval is how often RunEvents asks the
// EventRecorder whether its job should cancel.
const DefaultCancelPollInterval = 500 * time.Millisecond

// tokenTTL bounds how long after a claim its RunEvents stream may still be
// bound: a worker has thirty seconds to open the stream before the token
// expires and the job has to be re-claimed.
const tokenTTL = 30 * time.Second

// maxConnectionAge forces every connection to cycle at most once a day,
// independently of the worker's own post-renewal reconnect
// (internal/worker.ReconnectingClient.Redial). This is the backstop: a
// worker whose proactive reconnect silently fails (a transient dial
// error, an older binary before that fix) would otherwise keep an
// already-completed TLS handshake past its certificate's expiry — the
// server re-verifies the peer certificate's validity window on every
// RPC, so that connection would then fail every call at day 90 for no
// fixable reason, "revoked"-looking to the operator even though a fresh,
// valid certificate sits on disk. 24h keeps every connection's negotiated
// peer certificate well within the 90-day leaf lifetime (renewal itself
// triggers at day 60, two-thirds through — a full 24h cycle is nowhere
// near that margin) and matches the cadence gRPC's own docs recommend for
// periodic connection rotation.
//
// MaxConnectionAgeGrace is deliberately left unset (gRPC's own default:
// effectively infinite). Reaching MaxConnectionAge only sends a GOAWAY,
// which stops the client from starting NEW RPCs on that transport and
// makes it dial a fresh one for them — it does not touch RPCs already in
// flight. A worker's RunEvents stream for a run that is still going does
// not start a new RPC, so it is unaffected and keeps working on the old
// transport until it finishes on its own; ansible runs routinely take
// hours, and a grace period would eventually hard-close that transport
// out from under a run still in progress; there is no run-length limit in
// this plan, so no finite grace is safe to pick. Revocation, which is the
// one case that must cut a stream immediately, already does that itself
// through StreamRegistry — it never relied on this setting.
const maxConnectionAge = 24 * time.Hour

// Deps wires the server's dependencies. CA and Workers are the concrete
// services the transport needs by value; the rest are the narrow ports
// Task 5 implements. Clock drives the binding-token TTL.
type Deps struct {
	CA      *ca.CA
	Workers *workers.Service
	// Agents is the agent registry (v0.3a): the interceptor resolves every
	// presented agent certificate's serial here. Required when AgentService
	// is set.
	Agents *agents.Service
	// AgentService is the second service class served on the shared
	// listener (agentpb.AgentServiceServer, built in internal/agentapi);
	// nil keeps the listener worker-only.
	AgentService agentpb.AgentServiceServer
	Claims       Claimer
	Events       EventRecorder
	Results      ResultRecorder
	Audit        SystemAuditor
	// Repos answers ListRepositories; nil answers it Unimplemented, as a
	// manager older than the call does.
	Repos RepoLister
	Clock func() time.Time
	// Log is where everything this package writes goes — the server
	// certificate source's background work and every request-path site,
	// which reach it through Server.log(). nil is slog.Default()
	// (backlog 2.64, completed under 2.68).
	Log *slog.Logger
	// Version is the manager's build version. A worker or agent whose
	// build is outside the supported range against it is logged once per
	// process (backlog 7.3, internal/versioncompat); empty or "dev"
	// judges nothing.
	Version string

	// CancelPollInterval overrides DefaultCancelPollInterval; zero keeps
	// the default. Injected so tests can poll without waiting half a
	// second per tick.
	CancelPollInterval time.Duration

	// NewTicker builds the cancel-poll ticker; zero uses time.NewTicker.
	// Injected so tests can tick deterministically.
	NewTicker func(time.Duration) Ticker

	// Streams tracks open event streams per worker so a revocation can end
	// them; nil builds a private registry.
	Streams *StreamRegistry

	// tls is the transport credentials newServer builds from the CA; not
	// set by callers.
	tls credentials.TransportCredentials
}

// Server implements workerpb.WorkerServiceServer on top of Deps.
type Server struct {
	workerpb.UnimplementedWorkerServiceServer
	deps        Deps
	registry    *tokenRegistry
	streams     *StreamRegistry
	enrollLimit *clientip.Limiter
	// skew remembers which workers were already warned about.
	skew versioncompat.Warner
}

// newServer builds the Server: the gRPC listener's server certificate
// source (orgID nil and workerName empty make Issue take the server-cert
// path: ServerAuth, DNS SAN from the CA config's listen host; re-issued in
// memory as it ages, see servercert.go) and the TLS configuration that
// verifies a client certificate against the instance CA whenever one is
// presented. Whether a method needs one is the interceptor's decision.
func newServer(deps Deps) (*Server, error) {
	if deps.Clock == nil {
		return nil, fmt.Errorf("grpcsrv: Clock must be set")
	}
	if deps.CA == nil || deps.Workers == nil {
		return nil, fmt.Errorf("grpcsrv: CA and Workers must be set")
	}
	if deps.AgentService != nil && deps.Agents == nil {
		return nil, fmt.Errorf("grpcsrv: AgentService requires the Agents registry")
	}
	caPool, _ := deps.CA.Pool()
	certs, err := newServerCertSource(deps.CA, deps.Clock, deps.Log)
	if err != nil {
		return nil, err
	}
	// A client certificate is verified when presented and required by the
	// interceptor for every method except Enroll (auth.go).
	tlsCfg := &tls.Config{
		GetCertificate: certs.get,
		ClientAuth:     tls.VerifyClientCertIfGiven,
		ClientCAs:      caPool,
		MinVersion:     tls.VersionTLS13,
	}
	deps.tls = credentials.NewTLS(tlsCfg)
	if deps.CancelPollInterval == 0 {
		deps.CancelPollInterval = DefaultCancelPollInterval
	}
	if deps.Streams == nil {
		deps.Streams = NewStreamRegistry()
	}
	return &Server{deps: deps, registry: newTokenRegistry(deps.Clock), streams: deps.Streams,
		enrollLimit: clientip.NewLimiter(enrollLimit, enrollWindow, deps.Clock)}, nil
}

// New builds the Server and returns it wrapped in a ready-to-serve
// *grpc.Server with the service registered. The listener is left to the
// caller (internal/app serves on PULSIX_GRPC_LISTEN).
func New(ctx context.Context, deps Deps) (*grpc.Server, error) {
	if err := deps.CA.Ensure(ctx); err != nil {
		return nil, fmt.Errorf("ensure CA for gRPC server: %w", err)
	}
	srv, err := newServer(deps)
	if err != nil {
		return nil, err
	}
	return srv.newGRPCServer(), nil
}

// newGRPCServer builds the *grpc.Server: mTLS credentials, the
// recovery and authenticate interceptors on both call shapes, and the WorkerService.
func (s *Server) newGRPCServer() *grpc.Server {
	gs := grpc.NewServer(
		grpc.Creds(s.deps.tls),
		// Explicit, documented message limits (workerpb/limits.go): claims
		// carry whole inventory snapshots, far past gRPC's 4 MiB default.
		grpc.MaxSendMsgSize(workerpb.MaxManagerToWorkerBytes),
		grpc.MaxRecvMsgSize(workerpb.MaxWorkerToManagerBytes),
		// Recovery first: the outermost interceptor sees a panic from the
		// auth interceptors' own code (registry lookups, certificate
		// checks) as well as from every handler.
		grpc.ChainUnaryInterceptor(s.recoverUnaryInterceptor, s.authUnaryInterceptor),
		grpc.ChainStreamInterceptor(s.recoverStreamInterceptor, s.authStreamInterceptor),
		// Backstop for a stale certificate on a long-lived connection; see
		// maxConnectionAge's own comment. No MaxConnectionAgeGrace: gRPC's
		// default lets an in-flight RunEvents stream run to completion.
		grpc.KeepaliveParams(keepalive.ServerParameters{
			MaxConnectionAge: maxConnectionAge,
		}),
	)
	workerpb.RegisterWorkerServiceServer(gs, s)
	// The agent service rides the same listener, mTLS credentials and
	// interceptors; the interceptor segregates the two certificate classes
	// by method (auth.go).
	if s.deps.AgentService != nil {
		agentpb.RegisterAgentServiceServer(gs, s.deps.AgentService)
	}
	return gs
}

// tokenRegistry maps a claimed job to the binding token its worker must
// present when opening the RunEvents stream. The registry lives in
// process: tokens are single-use, short-lived (tokenTTL) and reissued by
// the next claim, so a restart simply unbinds any stream a worker might
// still want to open.
type tokenRegistry struct {
	mu      sync.Mutex
	entries map[uuid.UUID]boundToken
	now     func() time.Time
}

// boundToken is the claim's token and the instant it expires.
type boundToken struct {
	token     string
	expiresAt time.Time
}

func newTokenRegistry(now func() time.Time) *tokenRegistry {
	return &tokenRegistry{entries: map[uuid.UUID]boundToken{}, now: now}
}

// register records a fresh claim binding, dropping expired ones first so
// the map stays bounded by live claims.
func (r *tokenRegistry) register(jobID uuid.UUID, token string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	for id, b := range r.entries {
		if now.After(b.expiresAt) {
			delete(r.entries, id)
		}
	}
	r.entries[jobID] = boundToken{token: token, expiresAt: now.Add(tokenTTL)}
}

// consume validates the binding (known job, matching token, not expired)
// and removes it — the stream is single-use.
func (r *tokenRegistry) consume(jobID uuid.UUID, token string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, ok := r.entries[jobID]
	if !ok || b.token != token || r.now().After(b.expiresAt) {
		return false
	}
	delete(r.entries, jobID)
	return true
}

// lookup exposes a binding to tests.
func (r *tokenRegistry) lookup(jobID uuid.UUID) (boundToken, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, ok := r.entries[jobID]
	return b, ok
}

// log is where this server reports. Deps.Log when wired, the global
// logger otherwise — the request path used slog directly, so a host
// that configures its own handler saw none of it (backlog 2.64).
func (s *Server) log() *slog.Logger {
	if s.deps.Log != nil {
		return s.deps.Log
	}
	return slog.Default()
}
