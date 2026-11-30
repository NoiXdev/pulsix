// The agent loop: the agent binary's heartbeat. Forever: make sure a
// valid identity exists (enroll with the one-time token when not — never
// again afterwards), renew the certificate inside its last third of
// lifetime, then hold one AgentStream open — heartbeats at the configured
// cadence, facts at start and every facts interval, manager acks consumed
// — and reconnect with backoff (1 s doubling, capped at 60 s) on stream
// or dial errors. Context cancellation is the clean shutdown, the zero
// error: manager downtime is NEVER an error exit (a refused enrollment
// and a missing identity are — those are configuration, and systemd
// handles crashes by restarting; the loop only ever exits on shutdown or
// on something no retry can fix). A reconnect never re-enrolls: the
// identity on disk wins and is renewed, not replaced.
//
// Log hygiene: ids, durations and the agent's own name — never the token,
// the certificate or the key (pinned by the no-secrets log-capture test).
package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"os"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/noixdev/pulsix/internal/agent/checks"
	"github.com/noixdev/pulsix/internal/agent/checks/plugins"
	"github.com/noixdev/pulsix/internal/agent/logring"
	"github.com/noixdev/pulsix/internal/agent/pairing"
	"github.com/noixdev/pulsix/internal/agent/probes"
	"github.com/noixdev/pulsix/internal/agent/secrets"
	"github.com/noixdev/pulsix/internal/agent/statuspage"
	"github.com/noixdev/pulsix/internal/enrolltoken"
	"github.com/noixdev/pulsix/internal/pb/agentpb"
	"github.com/noixdev/pulsix/internal/probe"
)

// Sentinels the binary maps to exit codes. Both carry the same remediation
// (a fresh enrollment token is the fix); only the cause differs.
var (
	// ErrNoEnrollment: no valid identity on disk and no token to enroll
	// with — the operator must act.
	ErrNoEnrollment = errors.New("no valid agent identity in the data dir and no PULSIX_ENROLL_TOKEN to enroll with — create a new enrollment token on the manager, set PULSIX_ENROLL_TOKEN and restart the agent")
	// ErrEnrollRefused: the manager (or the token format) actively refused
	// the enrollment — expired, used up, unknown or a taken name.
	ErrEnrollRefused = errors.New("the manager refused the enrollment — create a new enrollment token and restart the agent with it")
)

// Loop wiring constants.
const (
	maxBackoff     = 60 * time.Second
	streamDrainWit = 2 * time.Second
	// backoffJitter is the fraction of each reconnect delay that is
	// given up to chance. The ladder alone (1 s, 2 s, 4 s, ... capped at
	// 60 s) is deterministic, so a fault that cuts every stream in an
	// installation at the same instant — a manager restart, a database
	// failover — has the whole fleet come back in lockstep, in one
	// thundering herd per rung, into whatever is already struggling.
	// Jitter is subtracted, never added, so a delay stays inside
	// [d/2, d]: the cap remains a cap and the first retry still happens
	// within a second.
	backoffJitter = 0.5
)

// Collector gathers host facts for one push. The production
// implementation wraps internal/agent/facts.Collect; tests inject fakes.
type Collector interface {
	Collect(ctx context.Context) (map[string]string, error)
}

// EnrollClient is the pinned connection the first enrollment rides (the
// one connection kind that needs no client certificate).
type EnrollClient interface {
	Enroll(ctx context.Context, req *agentpb.EnrollRequest) (*agentpb.EnrollResponse, error)
	Close() error
}

// AgentClient is the mTLS connection the stream and renewals ride.
type AgentClient interface {
	Renew(ctx context.Context, req *agentpb.RenewRequest) (*agentpb.EnrollResponse, error)
	AgentStream(ctx context.Context) (Stream, error)
	Close() error
}

// Stream is the agent's bidi session: heartbeats and facts out,
// acknowledgements in. Context is the RPC's own — the loop cancels it to
// end the session from the send side, which unblocks a blocked Recv.
type Stream interface {
	Send(*agentpb.AgentMessage) error
	Recv() (*agentpb.ManagerMessage, error)
	CloseSend() error
	Context() context.Context
}

// Dialer opens the two connection kinds. The production dialer
// (dial.go) builds gRPC connections over TLS; the loop tests inject
// fakes.
type Dialer interface {
	// DialEnroll dials the manager pinned to the token's CA fingerprint —
	// the first-connect TLS the worker's enrollment mirrors.
	DialEnroll(ctx context.Context, tok enrolltoken.Token) (EnrollClient, error)
	// DialAgent dials mTLS presenting id's certificate.
	DialAgent(ctx context.Context, id *Identity) (AgentClient, error)
}

// Ticker is the periodic-tick source the stream session's send loop
// runs on; injected so cadence tests tick deterministically.
type Ticker interface {
	C() <-chan time.Time
	Stop()
}

// tickerFactory builds one ticker per interval.
type tickerFactory func(time.Duration) Ticker

// bufferWindow is the disconnect buffer's size (checks.Buffer): 15
// minutes of samples at the configured intervals, per the design's own
// "Disconnected agent" decision.
const bufferWindow = 15 * time.Minute

// Loop is the agent's connection loop. NewLoop wires it; Run drives it
// until its context is cancelled.
type Loop struct {
	cfg    Config
	dial   Dialer
	facts  Collector
	log    *slog.Logger
	now    func() time.Time
	sleep  func(ctx context.Context, d time.Duration) error
	ticker tickerFactory
	// rand returns a value in [0,1) and is the reconnect backoff's
	// jitter source, injected so the cadence tests stay deterministic.
	rand func() float64
	// protect guards the data directory (ensureDataDir).
	protect protector

	// registry is the check plugins the scheduler runs (plugins.Registry;
	// tests inject fakes).
	registry map[string]checks.Plugin
	// secrets is the configuration file's watcher: every heartbeat reports
	// its names and state, and the scheduler hands its fields to the
	// plugins that ask (secrets_wiring.go).
	secrets   *secrets.Watcher
	scheduler *checks.Scheduler
	buffer    *checks.Buffer

	// probes runs the synthetic probes the manager assigns this agent for
	// other hosts (probes_wiring.go); probeBuffer is their disconnect
	// ring. probeRegistry and probeTicker are test overrides (nil: the
	// runner's defaults and the loop's ticker factory).
	probes        *probes.Runner
	probeBuffer   *checks.Ring[probes.Result]
	probeRegistry probe.Registry
	probeTicker   tickerFactory

	// lookTicker is the periodic look's ticker factory when a test sets one
	// apart; nil uses ticker (localchecks.go).
	lookTicker tickerFactory
	// localMu serialises looking at the file and applying its local checks
	// and probe policy (lookAndApplyLocal, probes_policy.go) and guards
	// shadowed: the local keys a check from the manager shadowed at the
	// last look, so a change is logged once.
	localMu  sync.Mutex
	shadowed []string

	// checkRoute is where check results and inventories go, probeRoute
	// where probe results go: which stream session, if any, currently
	// receives them live. Each has its own lock (backlog 3.136), so the
	// probe ring's replay never holds up live check results. A sink's
	// buffer write happens under its route's lock too, so it cannot land
	// in a ring the activation has drained (backlog 3.80). See
	// routeResults (route.go), activateChecks, activateProbes and
	// deactivateSender (session.go).
	checkRoute route
	probeRoute route
	// pendingInventory holds, under checkRoute's lock, the latest
	// inventory per check key produced while no stream was up
	// (inventory.go).
	pendingInventory map[string]*agentpb.VirtualizationInventory
	// afterRoute and beforeInstall are test seams, nil in production
	// (route_test.go). afterRoute runs on a result sink's goroutine once
	// its route's lock is released with the batch routed; beforeInstall
	// runs in each activation after its replay, just before the sender
	// goes live on that route, with the route's lock held.
	afterRoute    func()
	beforeInstall func(*route)
	// ackTimer is the ack window's timer (ack_window.go); nil is the
	// wall clock's, tests fire their own.
	ackTimer ackTimer

	// utf8Warn rate-limits handleResults' warning about dropped results.
	utf8Warn invalidUTF8Warner
	// redactWarn rate-limits the warning about results redaction pushed
	// past their bounds (redact.go).
	redactWarn invalidUTF8Warner
	// probeEvictWarn rate-limits the probe ring's overflow warning.
	probeEvictWarn probeEvictWarner
	// drops counts what both rings dropped since the loop was built, for
	// the heartbeat (backlog 3.27, drops.go).
	drops *dropCounter

	// logRing holds the last log lines for the status page (backlog
	// 3.132); nil when the binary keeps none (tests).
	logRing *logring.Ring
	// status records what the loop sent and heard, and statusPage serves
	// it when agent.yaml turns the page on (status.go).
	status     *statusRecorder
	statusPage *statuspage.Controller
	// statusPageListen is a test seam: how the page opens its listener
	// (nil: the default).
	statusPageListen func(ctx context.Context, network, addr string) (net.Listener, error)

	// Pairing (backlog 3.137c, pairing_wiring.go): pairing is nil without
	// --pairing; pairable is whether this agent may await pairing at all
	// (no manager and no token in its environment). pairer, handoffPath
	// and handoffAllow are test seams. pairingID names the confirmed
	// request being enrolled. paired and pairingGraceUntil are guarded by
	// localMu; endpointMu guards cfg.ManagerAddr and cfg.ServerName,
	// which a pairing changes while the status page reads them.
	pairing         *pairing.Service
	pairable        bool
	pairer          pairing.Pairer
	handoffPath     string
	handoffAllow    func(uint32) bool
	handoffSet      bool
	handoff         *pairing.HandoffServer
	pairingID       string
	pairingDeadline time.Time
	// afterPairingResult is a test seam (withAfterPairingResult).
	afterPairingResult func()
	paired             *pairing.Record
	pairingGraceUntil  time.Time
	endpointMu         sync.Mutex
}

// LoopOption overrides injected dependencies for tests.
type LoopOption func(*Loop)

// WithNow replaces the wall clock (validity windows, renewal checks).
func WithNow(fn func() time.Time) LoopOption { return func(l *Loop) { l.now = fn } }

// WithSleep replaces the interruptible backoff sleep (tests fake clocks
// this way; the production sleep waits on ctx).
func WithSleep(fn func(ctx context.Context, d time.Duration) error) LoopOption {
	return func(l *Loop) { l.sleep = fn }
}

// WithLogger replaces the structured stderr logger.
func WithLogger(logger *slog.Logger) LoopOption { return func(l *Loop) { l.log = logger } }

// WithTicker replaces the ticker factory (heartbeat and facts cadence).
func WithTicker(fn tickerFactory) LoopOption { return func(l *Loop) { l.ticker = fn } }

// WithRand replaces the reconnect backoff's jitter source (tests pin it;
// production uses math/rand/v2).
func WithRand(fn func() float64) LoopOption { return func(l *Loop) { l.rand = fn } }

// WithLogRing hands the loop the ring its logger tees into: the loop makes
// it replace secret values before a line is stored, and the status page
// shows its lines (backlog 3.132).
func WithLogRing(r *logring.Ring) LoopOption { return func(l *Loop) { l.logRing = r } }

// withProtector replaces the data directory's protector (tests: the
// Windows protector would refuse a temp dir the test user owns).
func withProtector(p protector) LoopOption { return func(l *Loop) { l.protect = p } }

// withRegistry replaces the check plugins (tests: a fake SecretPlugin).
func withRegistry(reg map[string]checks.Plugin) LoopOption {
	return func(l *Loop) { l.registry = reg }
}

// NewLoop wires the loop. No connection is opened here — Run dials. The
// secrets watcher, scheduler and buffer are built AFTER options are
// applied, so they use whatever clock, ticker factory and protector the
// caller (or a test) installed rather than the defaults.
func NewLoop(cfg Config, dial Dialer, facts Collector, opts ...LoopOption) *Loop {
	l := &Loop{
		cfg:      cfg,
		dial:     dial,
		facts:    facts,
		now:      time.Now,
		sleep:    interruptibleSleep,
		ticker:   newWallTicker,
		rand:     rand.Float64,
		protect:  newProtector(),
		log:      slog.Default(),
		registry: plugins.Registry(),
	}
	for _, o := range opts {
		o(l)
	}
	l.secrets = l.newSecretsWatcher()
	if l.logRing != nil {
		// The watcher publishes its redactor without a lock, so this is
		// safe from inside a log write made while the watcher holds its
		// own mutex.
		l.logRing.SetRedact(func(s string) string { return l.secrets.Redactor().Redact(s) })
	}
	l.scheduler = checks.NewScheduler(l.registry, l.now, l.checksTicker,
		checks.WithSecrets(secretsSource{l.secrets}), checks.WithCommands(commandsSource{l.secrets}),
		checks.WithLogger(l.log), checks.WithInventorySink(l.handleInventory))
	l.buffer = checks.NewBuffer(bufferWindow, l.now)
	l.probes = l.newProbeRunner()
	l.probeBuffer = newProbeBuffer(l.now)
	// Elapsed is l.now's own difference: with the wall clock both readings
	// carry a monotonic one, which Sub uses, so a clock step at boot does
	// not move it; a test's fake clock makes since its start exactly.
	start := l.now()
	l.drops = newDropCounter(l.now, func() time.Duration { return l.now().Sub(start) })
	l.status = newStatusRecorder()
	l.newPairing()
	l.statusPage = l.newStatusPage()
	return l
}

// checksTicker adapts the loop's own ticker factory to
// internal/agent/checks's identically-shaped Ticker interface — a
// signature conversion only: any value satisfying agent.Ticker already
// satisfies checks.Ticker by having the same two methods.
func (l *Loop) checksTicker(d time.Duration) checks.Ticker { return l.ticker(d) }

// Run keeps the agent connected until ctx is cancelled. The state machine
// per iteration: a valid identity renews when the renewal window is open
// and then holds the stream; an invalid or missing identity enrolls (the
// token is the credential) or fails with the remediation error.
func (l *Loop) Run(ctx context.Context) error {
	// Nothing is read from the data directory before it passes: on
	// Windows a directory someone else owns, or files planted in it, must
	// stop the agent rather than become its identity and trusted CA.
	if err := ensureDataDir(l.protect, l.cfg.DataDir, l.cfg.DataDirIsDefault, l.cfg.SecretsPath, l.log); err != nil {
		return err
	}
	id, why, err := LoadIdentityDetail(l.cfg.DataDir)
	if err != nil {
		return fmt.Errorf("load agent identity from %s: %w", l.cfg.DataDir, err)
	}
	if err := l.restorePairing(id); err != nil {
		l.log.ErrorContext(ctx, err.Error())
		return err
	}
	defer l.closePairing()
	l.log.InfoContext(ctx, "pulsix agent starting", "manager", l.cfg.ManagerAddr,
		"data_dir", l.cfg.DataDir, "agent_name", l.cfg.AgentName, "version", l.cfg.Version,
		"heartbeat_interval", l.cfg.HeartbeatInterval, "facts_interval", l.cfg.FactsInterval,
		"config_interval", l.cfg.ConfigInterval)
	l.status.started(l.now())
	if id.Valid(l.now()) {
		l.status.setIdentity(id)
	}
	// The first look at the secrets file, so its outcome is logged at
	// start rather than with the first heartbeat or check that needs it,
	// and its local checks are in the scheduler before it starts. It also
	// starts the status page when the file asks for it; the page stops
	// when Run returns.
	l.lookAndApplyLocal()
	defer l.statusPage.Close()
	// The page starts off this path; waiting for it once here (about a
	// second at most) lets the first heartbeat report what is served.
	l.statusPage.AwaitStart()
	if !id.Valid(l.now()) {
		// why says WHICH of the two unusable cases this is (backlog
		// 2.103). Both re-enrol, so the agent behaves the same either
		// way — but an operator watching an agent re-enrol repeatedly
		// needs to know whether its files are missing or whether they
		// are there and unreadable, and the line used to read
		// identically for both. It is empty when the identity loaded
		// and merely expired or lacks the org SAN, which Valid also
		// refuses.
		l.log.InfoContext(ctx, "no valid agent identity; enrollment path", "data_dir", l.cfg.DataDir, "reason", identityReason(id, why))
	}

	// The scheduler runs for the whole process lifetime, independent of
	// any single stream session: a disconnected agent keeps measuring
	// into the buffer rather than stopping just because the connection
	// did ("Disconnected agent" decision). handleResults (session.go)
	// routes each batch to whichever session is currently connected, or
	// to the buffer when none is.
	//
	// Its own context is derived from ctx but cancelled unconditionally
	// when Run returns, on every path — not only "ctx was cancelled".
	// Run can also exit early on its own (ErrNoEnrollment,
	// ErrEnrollRefused, ...) while the CALLER's ctx stays alive; without
	// this, the scheduler goroutine would run on indefinitely with
	// nothing left to feed it. The two deferred closures below run in
	// LIFO order, so schedCancel fires BEFORE the bounded wait — the
	// wait almost never actually blocks.
	schedCtx, schedCancel := context.WithCancel(ctx)
	schedulerDone := make(chan error, 1)
	go func() { schedulerDone <- l.scheduler.Run(schedCtx, l.handleResults) }()
	defer func() {
		select {
		case err := <-schedulerDone:
			if err != nil {
				l.log.WarnContext(ctx, "the check scheduler ended with an error", "err", err)
			}
		case <-time.After(streamDrainWit):
		}
	}()
	// The probe runner lives as long as the scheduler, for the same
	// reason: a disconnected agent keeps probing into its ring. Its Run
	// returns once every probe it started has finished, which
	// cancellation makes prompt; the wait is bounded all the same.
	probesDone := make(chan struct{})
	go func() {
		defer close(probesDone)
		l.probes.Run(schedCtx, l.handleProbeResults)
	}()
	defer func() {
		select {
		case <-probesDone:
		case <-time.After(streamDrainWit):
			l.log.WarnContext(ctx, "the probe runner did not stop in time")
		}
	}()
	// The periodic look at the file lives as long as the scheduler, so local
	// checks follow the file while no stream is up; it stops with schedCtx
	// and Run waits for it.
	lookDone := l.startLocalLook(schedCtx)
	defer func() { <-lookDone }()
	defer schedCancel()

	backoffShift := 0
	for {
		if ctx.Err() != nil {
			return nil
		}
		if id.Valid(l.now()) {
			if id.NeedsRenewal(l.now()) {
				next, err := l.renew(ctx, id)
				if err != nil {
					if ctx.Err() != nil {
						return nil // shutdown, not a renewal failure
					}
					d := l.jitteredBackoff(backoffShift)
					backoffShift = nextBackoffShift(backoffShift)
					l.log.WarnContext(ctx, "certificate renewal failed; backing off", "backoff", d, "err", err)
					if err := l.sleep(ctx, d); err != nil {
						return nil
					}
					continue
				}
				id = next
				l.status.setIdentity(id)
			}
			if err := l.streamSession(ctx, id); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				d := l.jitteredBackoff(backoffShift)
				backoffShift = nextBackoffShift(backoffShift)
				l.logStreamError(ctx, err, d, id)
				if err := l.sleep(ctx, d); err != nil {
					return nil
				}
				continue
			}
			backoffShift = 0 // a clean session end resets the backoff
			continue
		}
		if l.cfg.EnrollToken == "" && l.pairable {
			// Installed without a token (plan 3.137c R1): wait for the
			// device's user to confirm a pairing, then enrol with the
			// token it exchanged.
			res, ok := l.awaitPairing(ctx)
			if !ok {
				return nil
			}
			if l.afterPairingResult != nil {
				l.afterPairingResult()
			}
			err := l.beginEnrolment(res)
			if errors.Is(err, errPairingCancelled) {
				continue
			}
			if err != nil {
				l.pairing.Report(res.ID, fmt.Errorf("%w: %v", pairing.ErrEnrolFailed, err))
				l.log.ErrorContext(ctx, err.Error())
				return err
			}
			backoffShift = 0
			continue
		}
		if l.cfg.EnrollToken == "" {
			// Nothing valid on disk and nothing to enroll with: no retry
			// fixes this, so the loop reports the remediation instead of
			// spinning.
			l.log.ErrorContext(ctx, ErrNoEnrollment.Error())
			return ErrNoEnrollment
		}
		// A paired enrolment the user cancelled makes no further attempt,
		// even one that would succeed (re-review B).
		if l.pairingWithdrawn() {
			backoffShift = 0
			continue
		}
		next, err := l.enroll(ctx, id)
		switch {
		case err == nil:
			id = next
			l.status.setIdentity(id)
			backoffShift = 0
			l.log.InfoContext(ctx, "agent identity ready", "host_id", id.HostID())
			l.pairingEnrolled()
		case errors.Is(err, ErrBadEnrollAnswer):
			// The manager answered but the material failed verification:
			// a broken or lying answer, not a transport problem — the
			// same remediation as a refusal. A paired token goes back to
			// awaiting pairing instead.
			if l.pairingRefused(err) {
				continue
			}
			l.log.ErrorContext(ctx, err.Error())
			return fmt.Errorf("%w: %v", ErrEnrollRefused, err)
		case errors.Is(err, ErrSetupFailed):
			// A local setup failure (a read-only data dir, an unparseable
			// key): no retry fixes it, and no retry should keep burning
			// enrollment attempts against it.
			l.pairingSetupFailed(err)
			l.log.ErrorContext(ctx, err.Error())
			return err
		case isEnrollUnreachable(err):
			// Manager downtime or a network blip: transient, never an
			// error exit — systemd owns crash recovery, the loop owns
			// waiting out an unreachable manager. A paired enrolment
			// gives up at its deadline instead (pairing_wiring.go).
			if l.pairingGiveUp(err) {
				backoffShift = 0
				continue
			}
			d := l.jitteredBackoff(backoffShift)
			backoffShift = nextBackoffShift(backoffShift)
			l.log.WarnContext(ctx, "could not reach the manager to enroll; backing off",
				"backoff", d, "err", err)
			if err := l.sleep(ctx, d); err != nil {
				return nil
			}
		default:
			// A definite refusal (unknown/expired/used-up token, taken
			// name, malformed CSR): no retry fixes it — except a paired
			// token's, which goes back to awaiting pairing.
			if l.pairingRefused(err) {
				continue
			}
			l.log.ErrorContext(ctx, ErrEnrollRefused.Error(), "err", err)
			return fmt.Errorf("%w: %v", ErrEnrollRefused, err)
		}
	}
}

// logStreamError reports a failed stream session. An Unauthenticated
// error is the manager refusing the presented certificate — revocation or
// a replacement, not a transport problem — and names the operator's fix;
// everything else is logged as the transient failure it is.
func (l *Loop) logStreamError(ctx context.Context, err error, d time.Duration, id *Identity) {
	if status.Code(err) == codes.Unauthenticated {
		l.log.ErrorContext(ctx, "the manager refused this agent's certificate (revoked, replaced or expired); "+
			"enroll anew with a new enrollment token if this agent should keep running",
			"backoff", d, "host_id", id.HostID())
		return
	}
	l.log.WarnContext(ctx, "agent stream failed; backing off", "backoff", d, "err", err)
}

// jitteredBackoff is what the loop actually sleeps: the ladder's delay
// for shift, minus a random slice of up to backoffJitter of it. See
// backoffJitter's own comment for why the fleet must not come back in
// lockstep.
func (l *Loop) jitteredBackoff(shift int) time.Duration {
	base := backoff(shift)
	return base - time.Duration(float64(base)*backoffJitter*l.rand())
}

// backoff is the exponential delay for the given shift, capped — the
// ladder before jitter.
func backoff(shift int) time.Duration {
	d := time.Second << uint(shift)
	if d > maxBackoff || d <= 0 {
		return maxBackoff
	}
	return d
}

// nextBackoffShift advances the shift; anything past the cap stays.
func nextBackoffShift(shift int) int {
	if shift < 6 {
		return shift + 1 // 1s << 6 = 64s is past the 60s cap
	}
	return shift
}

// drainRecv waits for the receive goroutine to notice the session is
// over, bounded — a cancel kills the RPC underneath it, so the wait is
// normally instant.
func (l *Loop) drainRecv(recvErr <-chan error) {
	select {
	case err := <-recvErr:
		// The session is over and whatever ended it was handled already;
		// how the receive side noticed is only worth a debug line.
		if err != nil {
			l.log.Debug("agent stream receive ended", "err", err)
		}
	case <-time.After(streamDrainWit):
	}
}

// interruptibleSleep is the production sleep: the full duration, or until
// ctx is done.
func interruptibleSleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// probeWritable checks that dir accepts a create-and-remove of a
// temporary file, so a caller can refuse to spend an enrollment attempt
// on a write it already knows will fail (a read-only mount would burn the
// token and leave nothing on disk to show for it).
func probeWritable(dir string) error {
	f, err := os.CreateTemp(dir, ".writable-probe-*")
	if err != nil {
		return err
	}
	name := f.Name()
	_ = f.Close()
	return os.Remove(name)
}

// identityReason turns LoadIdentityDetail's reason into one an operator
// can act on, covering the third case it does not speak to: an identity
// that loaded fine and is simply not valid any more.
func identityReason(id *Identity, why string) string {
	switch {
	case why != "":
		return why
	case id == nil:
		return "no identity on disk"
	default:
		return "the identity on disk is no longer valid"
	}
}
