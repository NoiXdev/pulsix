// The in-process gRPC test harness for the agent service: the real
// grpcsrv listener machinery (mTLS, interceptors) with the agent service
// mounted on it, over a bufconn listener; the agents registry runs on
// in-memory fakes, the CA is real. No Docker involved.
package agentapi

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"log/slog"
	"math/big"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/test/bufconn"

	"github.com/noixdev/pulsix/internal/agents"
	"github.com/noixdev/pulsix/internal/ca"
	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/crypto"
	"github.com/noixdev/pulsix/internal/enrolltoken"
	"github.com/noixdev/pulsix/internal/grpcsrv"
	"github.com/noixdev/pulsix/internal/pb/agentpb"
	"github.com/noixdev/pulsix/internal/restoremark"
	"github.com/noixdev/pulsix/internal/workers"
)

// fakeProvisioner is the in-memory HostProvisioner: seeded hosts resolve,
// created hosts join the org's list, SetMonitored records the flip.
type fakeProvisioner struct {
	mu        sync.Mutex
	hosts     map[uuid.UUID][]string
	ids       []uuid.UUID
	monitored map[uuid.UUID]bool
	flipErr   error
}

func (f *fakeProvisioner) init() {
	if f.hosts == nil {
		f.hosts = map[uuid.UUID][]string{}
		f.monitored = map[uuid.UUID]bool{}
	}
}

func (f *fakeProvisioner) seedHost(orgID uuid.UUID, name string) uuid.UUID {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.init()
	id := uuid.Must(uuid.NewV7())
	f.hosts[orgID] = append(f.hosts[orgID], name)
	f.ids = append(f.ids, id)
	return id
}

func (f *fakeProvisioner) GetHost(_ context.Context, orgID, hostID uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, id := range f.ids {
		if id == hostID {
			return nil
		}
	}
	return agents.ErrNotFound
}

func (f *fakeProvisioner) CreateHost(_ context.Context, orgID, _ uuid.UUID, name string) (uuid.UUID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.init()
	for _, existing := range f.hosts[orgID] {
		if existing == name {
			return uuid.Nil, agents.ErrTokenConflict
		}
	}
	id := uuid.Must(uuid.NewV7())
	f.hosts[orgID] = append(f.hosts[orgID], name)
	f.ids = append(f.ids, id)
	return id, nil
}

func (f *fakeProvisioner) SetMonitored(_ context.Context, _, hostID uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.flipErr != nil {
		return f.flipErr
	}
	f.init()
	f.monitored[hostID] = true
	return nil
}

// monitoredOf exposes the flip state to tests.
func (f *fakeProvisioner) monitoredOf(hostID uuid.UUID) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.monitored[hostID]
}

// fakeAgentStore is the in-memory agents.Store. The claim mirrors the SQL
// store's shape: unknown tokens are refused directly, fn runs, then one
// use is consumed with the same "0 rows → refusal" semantics the
// conditional UPDATE carries — so two concurrent claims of the last use
// cannot both win.
type fakeAgentStore struct {
	mu                sync.Mutex
	tokens            map[uuid.UUID]agents.Token
	hashes            map[uuid.UUID][]byte
	agentsR           []agents.Agent
	certs             map[string]agents.AgentIdentity // serial → identity
	revokedC          map[string]bool
	touched           []string                   // "serial:version" per Touch or Heartbeat call
	reports           []agents.SecretsReport     // per Heartbeat call
	localReports      []agents.LocalChecksReport // per Heartbeat call
	configChecks      []configCheckCall          // per RecordConfigCheck call
	configCheckErr    error
	touchErr          error
	lookupErr         error
	revokeAfterLookup string
	orgErr            error // EnrollmentOrg fault
	claimErr          error // Claim fault (after fn)
	registerErr       error // Register fault
	faultNextLookup   bool  // arm: the next lookup proceeds, the one after fails
	faultAfterNext    bool

	probesSupported []probesSupportedCall // per Heartbeat call

	intervals   []intervalCall // per RecordHeartbeatInterval call
	intervalErr error
}

func newFakeAgentStore() *fakeAgentStore {
	return &fakeAgentStore{
		tokens:   map[uuid.UUID]agents.Token{},
		hashes:   map[uuid.UUID][]byte{},
		certs:    map[string]agents.AgentIdentity{},
		revokedC: map[string]bool{},
	}
}

func (f *fakeAgentStore) CreateToken(_ context.Context, t agents.Token, hash []byte) (agents.Token, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokens[t.ID], f.hashes[t.ID] = t, hash
	return t, nil
}

func (f *fakeAgentStore) ListTokens(_ context.Context, orgID uuid.UUID, now time.Time) ([]agents.Token, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []agents.Token
	for _, t := range f.tokens {
		if t.OrgID == orgID && t.UsedAt == nil && now.Before(t.ExpiresAt) {
			out = append(out, t)
		}
	}
	return out, nil
}

func (f *fakeAgentStore) RevokeToken(_ context.Context, orgID, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.tokens[id]
	if !ok || t.OrgID != orgID || t.UsedAt != nil {
		return agents.ErrNotFound
	}
	delete(f.tokens, id)
	return nil
}

func (f *fakeAgentStore) RevokeJobTokens(_ context.Context, orgID, jobID uuid.UUID) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for id, t := range f.tokens {
		if t.OrgID == orgID && t.JobID != nil && *t.JobID == jobID && t.UsedAt == nil {
			delete(f.tokens, id)
			n++
		}
	}
	return n, nil
}

func (f *fakeAgentStore) EnrollmentOrg(_ context.Context, id uuid.UUID) (uuid.UUID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.orgErr != nil {
		return uuid.Nil, f.orgErr
	}
	t, ok := f.tokens[id]
	if !ok {
		return uuid.Nil, agents.ErrTokenInvalid
	}
	return t.OrgID, nil
}

func (f *fakeAgentStore) Claim(_ context.Context, orgID, id uuid.UUID, _ func() time.Time, fn func(context.Context, agents.Token, []byte) error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.tokens[id]
	if !ok || t.OrgID != orgID {
		return agents.ErrTokenInvalid
	}
	if err := fn(context.Background(), t, f.hashes[id]); err != nil {
		return err
	}
	if f.claimErr != nil {
		return f.claimErr
	}
	if t.UsedAt != nil || t.Uses >= t.MaxUses {
		return agents.ErrTokenInvalid
	}
	t.Uses++
	if t.Uses >= t.MaxUses {
		used := time.Now()
		t.UsedAt = &used
	}
	f.tokens[id] = t
	return nil
}

// Renew is Register guarded like the real store: the serial renewed from
// must still be live, and the agent's reports are kept.
func (f *fakeAgentStore) Renew(_ context.Context, a agents.Agent, fromSerial string) error {
	f.mu.Lock()
	_, known := f.certs[fromSerial]
	live := known && !f.revokedC[fromSerial]
	f.mu.Unlock()
	if !live {
		return agents.ErrNotFound
	}
	return f.register(a, true)
}

func (f *fakeAgentStore) Register(_ context.Context, a agents.Agent) error {
	return f.register(a, false)
}

// register replaces the host's agent; keepReports carries the replaced
// row's secrets and local checks reports over, as a renewal does.
func (f *fakeAgentStore) register(a agents.Agent, keepReports bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.registerErr != nil {
		return f.registerErr
	}
	// Replace: every previous certificate of this host is revoked.
	for serial, identity := range f.certs {
		if identity.HostID == a.HostID && identity.OrgID == a.OrgID {
			f.revokedC[serial] = true
		}
	}
	for i := range f.agentsR {
		if f.agentsR[i].HostID == a.HostID && f.agentsR[i].OrgID == a.OrgID {
			if keepReports {
				a.Secrets, a.LocalChecks = f.agentsR[i].Secrets, f.agentsR[i].LocalChecks
			}
			f.agentsR[i] = a
			f.certs[a.CertSerial] = agents.AgentIdentity{OrgID: a.OrgID, HostID: a.HostID, Name: a.AgentName, Version: a.Version}
			return nil
		}
	}
	f.agentsR = append(f.agentsR, a)
	f.certs[a.CertSerial] = agents.AgentIdentity{OrgID: a.OrgID, HostID: a.HostID, Name: a.AgentName, Version: a.Version}
	return nil
}

// registeredKey is the key fingerprint the registry recorded with serial's
// certificate ("" when none, or serial is not the host's current one).
func (f *fakeAgentStore) registeredKey(serial string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, a := range f.agentsR {
		if a.CertSerial == serial {
			return a.CertPublicKeySHA256
		}
	}
	return ""
}

func (f *fakeAgentStore) RestoreWindow(context.Context) (*restoremark.Window, error) {
	return nil, nil
}

func (f *fakeAgentStore) AdoptCertificate(context.Context, agents.Agent, func(agents.AdoptionState) error) (agents.AgentIdentity, error) {
	return agents.AgentIdentity{}, agents.ErrNotFound
}

func (f *fakeAgentStore) GetBySerial(_ context.Context, serial string) (agents.AgentIdentity, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.faultNextLookup {
		// This lookup proceeds normally and arms the one after it — the
		// handler's post-track re-check — to fail.
		f.faultNextLookup = false
		f.faultAfterNext = true
	} else if f.faultAfterNext {
		f.faultAfterNext = false
		return agents.AgentIdentity{}, errors.New("db down")
	}
	if f.lookupErr != nil {
		return agents.AgentIdentity{}, f.lookupErr
	}
	id, ok := f.certs[serial]
	if !ok {
		return agents.AgentIdentity{}, agents.ErrNotFound
	}
	id.Serial = serial
	id.Revoked = f.revokedC[serial]
	if f.revokeAfterLookup == serial {
		f.revokeAfterLookup, f.revokedC[serial] = "", true
	}
	return id, nil
}

func (f *fakeAgentStore) Touch(_ context.Context, serial, version string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.touchErr != nil {
		return f.touchErr
	}
	f.touched = append(f.touched, serial+":"+version)
	for i := range f.agentsR {
		if f.agentsR[i].CertSerial == serial {
			now := time.Now()
			f.agentsR[i].LastSeen = &now
			f.agentsR[i].Version = version
		}
	}
	return nil
}

// Heartbeat is Touch plus the secrets and local checks reports, which it
// records and stores on the agent row the way the SQL store does.
func (f *fakeAgentStore) Heartbeat(ctx context.Context, serial, version string, secrets agents.SecretsReport, local agents.LocalChecksReport, probesSupported bool, statusPage *string, drops agents.ResultDrops) (agents.Names, error) {
	if err := f.Touch(ctx, serial, version); err != nil {
		return agents.Names{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.probesSupported = append(f.probesSupported, probesSupportedCall{serial, probesSupported})
	f.reports = append(f.reports, secrets)
	f.localReports = append(f.localReports, local)
	for i := range f.agentsR {
		if f.agentsR[i].CertSerial == serial {
			f.agentsR[i].Secrets = secrets
			f.agentsR[i].LocalChecks = local
			f.agentsR[i].StatusPage = statusPage
			f.agentsR[i].Drops = drops.Totals
			if drops.Loss != nil {
				f.agentsR[i].LastCheckLoss = drops.Loss
			}
			return agents.Names{Org: "Org " + f.agentsR[i].OrgID.String(), Host: "Host " + f.agentsR[i].HostID.String()}, nil
		}
	}
	return agents.Names{}, nil
}

// LocalChecksByHosts reads the stored local checks reports of the listed
// hosts' agents.
func (f *fakeAgentStore) LocalChecksByHosts(_ context.Context, orgID uuid.UUID, hostIDs []uuid.UUID) (map[uuid.UUID]agents.LocalChecksReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[uuid.UUID]agents.LocalChecksReport{}
	for _, a := range f.agentsR {
		if a.OrgID == orgID && slices.Contains(hostIDs, a.HostID) {
			out[a.HostID] = a.LocalChecks
		}
	}
	return out, nil
}

// HostsWithAgent names the listed hosts that run an agent.
func (f *fakeAgentStore) HostsWithAgent(_ context.Context, orgID uuid.UUID, hostIDs []uuid.UUID) (map[uuid.UUID]bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[uuid.UUID]bool{}
	for _, a := range f.agentsR {
		if a.OrgID == orgID && slices.Contains(hostIDs, a.HostID) {
			out[a.HostID] = true
		}
	}
	return out, nil
}

// configCheckCall is one RecordConfigCheck call.
type configCheckCall struct {
	serial, reported, expected string
}

// RecordConfigCheck records the call (configChecks) and fails with
// configCheckErr when it is set.
func (f *fakeAgentStore) RecordConfigCheck(_ context.Context, serial, reported, expected string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.configCheckErr != nil {
		return f.configCheckErr
	}
	f.configChecks = append(f.configChecks, configCheckCall{serial: serial, reported: reported, expected: expected})
	return nil
}

// recordedConfigChecks returns every successful RecordConfigCheck call.
func (f *fakeAgentStore) recordedConfigChecks() []configCheckCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]configCheckCall(nil), f.configChecks...)
}

// localChecksReports returns every Heartbeat call's local checks report.
func (f *fakeAgentStore) localChecksReports() []agents.LocalChecksReport {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]agents.LocalChecksReport(nil), f.localReports...)
}

// secretsReports returns every Heartbeat call's report.
func (f *fakeAgentStore) secretsReports() []agents.SecretsReport {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]agents.SecretsReport(nil), f.reports...)
}

func (f *fakeAgentStore) List(_ context.Context, orgID uuid.UUID) ([]agents.Agent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []agents.Agent
	for _, a := range f.agentsR {
		if a.OrgID == orgID {
			out = append(out, a)
		}
	}
	return out, nil
}

// GetByHost is the API's host-card read; this package's service never
// calls it, but the fake must satisfy the same Store.
func (f *fakeAgentStore) GetByHost(_ context.Context, orgID, hostID uuid.UUID) (agents.Agent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, a := range f.agentsR {
		if a.OrgID == orgID && a.HostID == hostID {
			return a, nil
		}
	}
	return agents.Agent{}, agents.ErrNotFound
}

func (f *fakeAgentStore) RecordFacts(context.Context, uuid.UUID, uuid.UUID, map[string]string) error {
	return nil
}

func (f *fakeAgentStore) Revoke(_ context.Context, orgID, hostID uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	row := -1
	for i, a := range f.agentsR {
		if a.HostID == hostID && a.OrgID == orgID {
			row = i
			break
		}
	}
	if row < 0 {
		return agents.ErrNotFound
	}
	for serial, id := range f.certs {
		if id.HostID == hostID && id.OrgID == orgID {
			f.revokedC[serial] = true
		}
	}
	f.agentsR = append(f.agentsR[:row], f.agentsR[row+1:]...)
	return nil
}

// touches returns every Touch call as "serial:version" pairs.
func (f *fakeAgentStore) touches() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.touched...)
}

// useOf reports a token's consumption state (tests assert a refused claim
// consumed nothing).
func (f *fakeAgentStore) useOf(id uuid.UUID) (uses int, used bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.tokens[id]
	if !ok {
		return 0, false
	}
	return t.Uses, t.UsedAt != nil
}

// setNameHint overwrites a stored token's hint, the way a token minted before
// CreateToken validated hints (backlog 3.50) can hold one it would refuse now.
func (f *fakeAgentStore) setNameHint(id uuid.UUID, hint string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.tokens[id]
	t.NameHint = hint
	f.tokens[id] = t
}

// armRevokeAfterLookup arms the post-track re-check race: the next
// GetBySerial still succeeds and then revokes the serial.
func (f *fakeAgentStore) armRevokeAfterLookup(serial string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revokeAfterLookup = serial
}

// armLookupFaultAfterNext makes the GetBySerial AFTER the next one fail —
// the interceptor's lookup succeeds, the handler's post-track re-check
// runs into the fault.
func (f *fakeAgentStore) armLookupFaultAfterNext() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.faultNextLookup = true
}

// fakeFacts records facts pushed through the FactsSink port.
type fakeFacts struct {
	mu    sync.Mutex
	calls []factCall
	err   error
}

type factCall struct {
	OrgID  uuid.UUID
	HostID uuid.UUID
	Facts  map[string]string
}

func (f *fakeFacts) RecordFacts(_ context.Context, orgID, hostID uuid.UUID, facts map[string]string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.calls = append(f.calls, factCall{OrgID: orgID, HostID: hostID, Facts: facts})
	return nil
}

func (f *fakeFacts) recorded() []factCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]factCall(nil), f.calls...)
}

// fakeChecks is the in-memory ChecksPort: a preset ResolvedSet per host,
// mutable between calls so a test can simulate a definition changing
// mid-stream (checkConfigFor's version is whatever the test put there —
// nothing here recomputes a real hash), and every RecordObservations
// batch it was ever handed. knownHosts, if non-nil, is which host ids
// RecordObservations accepts; any Observation for a host not in it is
// counted rejected, exactly like the real store's own unknown-host rule
// — a nil knownHosts accepts every host (the common case: most tests
// only care about the shape of the accepted/rejected counts, not a
// specific host list).
type fakeChecks struct {
	mu                sync.Mutex
	resolved          map[uuid.UUID]checks.ResolvedSet
	orgResolved       map[uuid.UUID]map[uuid.UUID]checks.ResolvedSet
	resolveErr        error
	resolveCalls      int
	uncachedCalls     int
	resolveOrgCount   int
	resolveHostsCount int
	knownHosts        map[uuid.UUID]bool
	recordedObs       []checks.Observation
	recordErr         error
}

func newFakeChecks() *fakeChecks {
	return &fakeChecks{
		resolved:    map[uuid.UUID]checks.ResolvedSet{},
		orgResolved: map[uuid.UUID]map[uuid.UUID]checks.ResolvedSet{},
	}
}

// setOrgResolved arms orgID's ResolveOrg answer: the whole map an
// organization-wide push walks. It is deliberately independent of
// setResolved's per-host answers, so a test can prove an org push never
// took the per-host path.
func (f *fakeChecks) setOrgResolved(orgID uuid.UUID, sets map[uuid.UUID]checks.ResolvedSet) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.orgResolved[orgID] = sets
}

// ResolveHosts answers from the same per-host map setResolved arms, so a
// batch push and a single-host push read the same fixture — and counts
// its own calls, which is how a test proves the batch resolved once
// rather than once per host.
func (f *fakeChecks) ResolveHosts(_ context.Context, _ uuid.UUID, hostIDs []uuid.UUID) (map[uuid.UUID]checks.ResolvedSet, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolveHostsCount++
	if f.resolveErr != nil {
		return nil, f.resolveErr
	}
	out := make(map[uuid.UUID]checks.ResolvedSet, len(hostIDs))
	for _, id := range hostIDs {
		out[id] = f.resolved[id]
	}
	return out, nil
}

// resolveHostsCalls reports how many times ResolveHosts was called.
func (f *fakeChecks) resolveHostsCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.resolveHostsCount
}

func (f *fakeChecks) ResolveOrg(_ context.Context, orgID uuid.UUID) (map[uuid.UUID]checks.ResolvedSet, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolveOrgCount++
	if f.resolveErr != nil {
		return nil, f.resolveErr
	}
	return f.orgResolved[orgID], nil
}

// resolveOrgCalls reports how many times ResolveOrg was called — the org
// push's own witness that one call covered the whole fleet.
func (f *fakeChecks) resolveOrgCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.resolveOrgCount
}

// setResolved arms hostID's ResolveHost answer; a host never armed
// resolves to an empty set with version "" (the same "nothing to run"
// shape an unmonitored host produces in the real resolver).
func (f *fakeChecks) setResolved(hostID uuid.UUID, rs checks.ResolvedSet) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolved[hostID] = rs
}

// ResolveHostCached is the heartbeat's resolve (backlog 3.19): it answers
// from the armed set and counts into resolveCalls.
func (f *fakeChecks) ResolveHostCached(_ context.Context, _, hostID uuid.UUID) (checks.ResolvedSet, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolveCalls++
	if f.resolveErr != nil {
		return checks.ResolvedSet{}, f.resolveErr
	}
	return f.resolved[hostID], nil
}

// ResolveHost is the uncached resolve, which the stream must no longer
// call per heartbeat; uncachedCalls counts it.
func (f *fakeChecks) ResolveHost(_ context.Context, _, hostID uuid.UUID) (checks.ResolvedSet, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uncachedCalls++
	if f.resolveErr != nil {
		return checks.ResolvedSet{}, f.resolveErr
	}
	return f.resolved[hostID], nil
}

func (f *fakeChecks) RecordObservations(_ context.Context, _ uuid.UUID, obs []checks.Observation) (checks.Ingest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.recordErr != nil {
		return checks.Ingest{}, f.recordErr
	}
	var res checks.Ingest
	for _, o := range obs {
		f.recordedObs = append(f.recordedObs, o)
		// The one rejection rule the real store applies, attributed the
		// way the real service attributes it — the clock and shape rules
		// live in checks.Service, which this fake stands in for whole.
		if f.knownHosts != nil && !f.knownHosts[o.HostID] {
			res.UnknownHost++
			continue
		}
		res.Accepted++
	}
	return res, nil
}

// resolveHostCalls reports how many times the heartbeat's resolve
// (ResolveHostCached) was called — the convergence test's own witness that
// a converged heartbeat still resolves (it must, since the comparison
// needs today's version) without that turning into a second push.
func (f *fakeChecks) resolveHostCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.resolveCalls
}

// uncachedResolveCalls reports how many times ResolveHost was called.
func (f *fakeChecks) uncachedResolveCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.uncachedCalls
}

// observations returns every Observation ever handed to RecordObservations,
// across every call, in call order.
func (f *fakeChecks) observations() []checks.Observation {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]checks.Observation(nil), f.recordedObs...)
}

// fakeAuditor records the audit events; recordErr injects a fault.
type fakeAuditor struct {
	mu        sync.Mutex
	events    []grpcsrv.SystemEvent
	recordErr error
}

func (f *fakeAuditor) Record(_ context.Context, ev grpcsrv.SystemEvent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.recordErr != nil {
		return f.recordErr
	}
	f.events = append(f.events, ev)
	return nil
}

func (f *fakeAuditor) recorded() []grpcsrv.SystemEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]grpcsrv.SystemEvent(nil), f.events...)
}

// fakeSigner wraps the real CA with a fault switch (the sign-error paths
// are otherwise unreachable: the CA cannot fail on demand).
type fakeSigner struct {
	inner *ca.CA
	err   error
}

func (f *fakeSigner) SignAgentCSR(csrPEM []byte, orgID uuid.UUID, agentName string) ([]byte, *x509.Certificate, error) {
	if f.err != nil {
		return nil, nil, f.err
	}
	return f.inner.SignAgentCSR(csrPEM, orgID, agentName)
}

func (f *fakeSigner) CAPEM() []byte { return f.inner.CAPEM() }

// stubWorkerStore keeps grpcsrv's Deps validation happy: the agent tests
// never exercise the worker surface, so every lookup is not-found.
type stubWorkerStore struct{}

func (s *stubWorkerStore) Create(_ context.Context, w workers.Worker, _ workers.Certificate) (workers.Worker, error) {
	return w, nil
}

func (s *stubWorkerStore) List(context.Context, uuid.UUID) ([]workers.Worker, error) { return nil, nil }
func (s *stubWorkerStore) GetByName(context.Context, uuid.UUID, string) (workers.Worker, error) {
	return workers.Worker{}, workers.ErrNotFound
}
func (s *stubWorkerStore) LookupSerial(context.Context, *big.Int) (workers.Worker, workers.Certificate, error) {
	return workers.Worker{}, workers.Certificate{}, workers.ErrNotFound
}
func (s *stubWorkerStore) Touch(context.Context, uuid.UUID, string) error            { return nil }
func (s *stubWorkerStore) AddCertificate(context.Context, workers.Certificate) error { return nil }
func (s *stubWorkerStore) Get(context.Context, uuid.UUID, uuid.UUID) (workers.Worker, error) {
	return workers.Worker{}, workers.ErrNotFound
}
func (s *stubWorkerStore) Revoke(context.Context, uuid.UUID, uuid.UUID) (workers.Worker, error) {
	return workers.Worker{}, workers.ErrNotFound
}
func (s *stubWorkerStore) ViewDetails(context.Context, uuid.UUID) (workers.ViewDetails, error) {
	return workers.ViewDetails{}, nil
}
func (s *stubWorkerStore) Delete(context.Context, uuid.UUID, uuid.UUID) error { return nil }
func (s *stubWorkerStore) CreateEnrollment(_ context.Context, e workers.Enrollment, _ []byte) (workers.Enrollment, error) {
	return e, nil
}
func (s *stubWorkerStore) ListEnrollments(context.Context, uuid.UUID, time.Time) ([]workers.Enrollment, error) {
	return nil, nil
}
func (s *stubWorkerStore) DeleteEnrollment(context.Context, uuid.UUID, uuid.UUID) error {
	return workers.ErrNotFound
}
func (s *stubWorkerStore) Enroll(context.Context, uuid.UUID, func() time.Time, func(workers.Enrollment, []byte) (workers.Worker, workers.Certificate, error)) (workers.Worker, error) {
	return workers.Worker{}, workers.ErrNotFound
}
func (s *stubWorkerStore) RestoreWindow(context.Context) (*restoremark.Window, error) {
	return nil, nil
}
func (s *stubWorkerStore) AdoptCertificate(context.Context, string, workers.Certificate, func(workers.AdoptionState) error) (workers.Worker, error) {
	return workers.Worker{}, workers.ErrNotFound
}

// harness is one fully wired listener: the real grpcsrv server (mTLS,
// interceptors, agent certificate class) with the agentapi Service
// mounted, over a bufconn listener.
type harness struct {
	t *testing.T

	ca       *ca.CA
	signer   *fakeSigner
	store    *fakeAgentStore
	prov     *fakeProvisioner
	sink     *fakeFacts
	audit    *fakeAuditor
	checks   *fakeChecks
	probes   *fakeProbes
	agentSvc *agents.Service
	svc      *Service
	gs       *grpc.Server
	lis      *bufconn.Listener
	logs     syncBuffer

	mu  sync.Mutex
	now time.Time
	// slept is the total the service paced itself by (Deps.Sleep); a test
	// may set sleepHook to replace the default, which moves the clock by
	// the wait and returns at once.
	slept     time.Duration
	sleepHook func(ctx context.Context, d time.Duration) error
}

func (h *harness) sleep(ctx context.Context, d time.Duration) error {
	h.mu.Lock()
	hook := h.sleepHook
	h.mu.Unlock()
	if hook != nil {
		return hook(ctx, d)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.slept += d
	h.now = h.now.Add(d)
	return nil
}

func (h *harness) sleptTotal() time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.slept
}

// syncBuffer collects what the injected logger writes; the service logs
// from several goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (h *harness) clock() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.now
}

func (h *harness) advance(d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.now = h.now.Add(d)
}

// newHarness wires the service with a facts sink; newHarnessWithoutFacts
// leaves Deps.Facts nil (the documented drop path); newHarnessWithChecks
// additionally wires an in-memory ChecksPort (h.checks) for the
// configuration-push and result-ingest tests.
func newHarness(t *testing.T) *harness { return newHarnessOpts(t, true, nil) }

func newHarnessWithoutFacts(t *testing.T) *harness { return newHarnessOpts(t, false, nil) }

func newHarnessWithChecks(t *testing.T) *harness {
	return newHarnessOpts(t, true, newFakeChecks())
}

// newHarnessOpts builds one harness. checksPort is a *fakeChecks, not the
// ChecksPort interface: assigning a nil interface value straight into
// Deps.Checks would be safe, but assigning a nil *fakeChecks WOULD NOT
// be — a nil concrete pointer boxed into an interface is a non-nil
// interface (the classic Go trap), and Deps.Checks == nil is exactly the
// check process/PushHost use to decide "no checks service wired". The nil
// check below happens on the concrete pointer, before it ever reaches the
// interface field, which is what keeps every existing call (passing
// literal nil) behaving as "no checks port" rather than panicking the
// first time something calls a method on it.
func newHarnessOpts(t *testing.T, withFacts bool, checksPort *fakeChecks) *harness {
	return newHarnessPort(t, withFacts, checksPort, nil)
}

// newHarnessPort is newHarnessOpts with one more knob: a ChecksPort that
// is NOT the in-memory fake. The contract-bound tests wire the REAL
// checks.Service there, because what they have to prove is that the
// domain service's own bounds are what the wire answers InvalidArgument
// for — a fake port returning a canned error would prove only the
// mapping, which is a different (and already pinned) claim.
func newHarnessPort(t *testing.T, withFacts bool, checksPort *fakeChecks, realPort ChecksPort) *harness {
	return newHarnessFull(t, withFacts, checksPort, realPort, nil, "")
}

// newHarnessVersion is newHarness for a manager that reports version as
// its own build version.
func newHarnessVersion(t *testing.T, version string) *harness {
	return newHarnessFull(t, true, nil, nil, nil, version)
}

// newHarnessWithProbes wires the checks fake and a probes fake (h.probes)
// for the probe-assignment and probe-result tests.
func newHarnessWithProbes(t *testing.T) *harness {
	return newHarnessFull(t, true, newFakeChecks(), nil, newFakeProbes(), "")
}

func newHarnessFull(t *testing.T, withFacts bool, checksPort *fakeChecks, realPort ChecksPort, probesPort *fakeProbes, version string, opts ...func(*Deps)) *harness {
	t.Helper()
	h := &harness{
		t:     t,
		store: newFakeAgentStore(),
		prov:  &fakeProvisioner{},
		sink:  &fakeFacts{},
		audit: &fakeAuditor{},
		now:   time.Now(),
	}
	var key [32]byte
	copy(key[:], "pulsix-agentapi-test-key-1")
	caInst, err := ca.New(&fakeCAStore{}, crypto.NewBox(key), ca.Config{CommonName: "pulsix-manager", ListenHost: "manager"})
	if err != nil {
		t.Fatal(err)
	}
	h.ca = caInst
	if err := h.ca.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.agentSvc = agents.NewService(h.store, agents.WithProvisioner(h.prov), agents.WithCA(h.ca))
	h.signer = &fakeSigner{inner: h.ca}
	deps := Deps{
		CA: h.signer, Agents: h.agentSvc, Audit: h.audit,
		Clock: h.clock, Sleep: h.sleep, Version: version, Log: slog.New(slog.NewTextHandler(&h.logs, nil)),
	}
	if withFacts {
		deps.Facts = h.sink
	}
	if checksPort != nil {
		h.checks = checksPort
		deps.Checks = checksPort
	}
	if realPort != nil {
		deps.Checks = realPort
	}
	if probesPort != nil {
		h.probes = probesPort
		deps.Probes = probesPort
	}
	for _, o := range opts {
		o(&deps)
	}
	h.svc, err = New(deps)
	if err != nil {
		t.Fatal(err)
	}
	// The stream registry is the agents service's revoke hook, exactly as
	// the app wiring does it.
	h.agentSvc.SetRevokeHook(h.svc.Streams())

	gs, err := grpcsrv.New(context.Background(), grpcsrv.Deps{
		CA: h.ca, Workers: workers.NewService(&stubWorkerStore{}, workers.WithSigner(h.ca)),
		Agents: h.agentSvc, AgentService: h.svc,
		Audit: h.audit, Clock: h.clock,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.gs = gs
	h.lis = bufconn.Listen(1024 * 1024)
	go func() { _ = h.gs.Serve(h.lis) }()
	t.Cleanup(h.gs.Stop)
	return h
}

// fakeCAStore keeps the sealed CA bytes in memory.
type fakeCAStore struct {
	mu    sync.Mutex
	saved []byte
}

func (f *fakeCAStore) Load(context.Context) ([]byte, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.saved, f.saved != nil, nil
}

func (f *fakeCAStore) Save(_ context.Context, sealed []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saved = sealed
	return nil
}

// newKeyAndCSR is what an agent does before Enroll or Renew.
func newKeyAndCSR(t *testing.T) (*ecdsa.PrivateKey, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	if err != nil {
		t.Fatal(err)
	}
	return key, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}))
}

// enrollToken creates an agent token and renders it in its wire form.
func (h *harness) enrollToken(orgID uuid.UUID, in agents.TokenInput) enrolltokenWire {
	h.t.Helper()
	tok, err := h.agentSvc.CreateToken(context.Background(), orgID, in)
	if err != nil {
		h.t.Fatal(err)
	}
	return enrolltokenWire{raw: enrolltoken.AgentString(tok), parsed: tok}
}

// enrolltokenWire carries the printed token and its parsed parts.
type enrolltokenWire struct {
	raw    string
	parsed enrolltoken.Token
}

// client dials the bufconn listener with (certPEM, keyPEM) as the client
// certificate — nil, nil means no client certificate at all.
func (h *harness) client(certPEM, keyPEM []byte) agentpb.AgentServiceClient {
	h.t.Helper()
	return agentpb.NewAgentServiceClient(h.conn(certPEM, keyPEM))
}

func (h *harness) conn(certPEM, keyPEM []byte) *grpc.ClientConn {
	h.t.Helper()
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, ServerName: "manager"}
	if certPEM != nil {
		cert, err := tls.X509KeyPair(certPEM, keyPEM)
		if err != nil {
			h.t.Fatal(err)
		}
		cfg.Certificates = []tls.Certificate{cert}
	}
	pool, _ := h.ca.Pool()
	cfg.RootCAs = pool
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return h.lis.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(credentials.NewTLS(cfg)),
	)
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// enroll calls Enroll anonymously with the given token, CSR and name.
func (h *harness) enroll(token, csr, name string) (*agentpb.EnrollResponse, error) {
	h.t.Helper()
	return h.client(nil, nil).Enroll(h.t.Context(), &agentpb.EnrollRequest{Token: token, CsrPem: csr, Name: name, Version: "v0.3a"})
}

// keyPEMOf serializes the enrolled agent's key for a follow-up connection.
func keyPEMOf(t *testing.T, key *ecdsa.PrivateKey) []byte {
	t.Helper()
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
}

// probesSupportedCall is one Heartbeat call's serial and flag.
type probesSupportedCall struct {
	serial    string
	supported bool
}

func (f *fakeAgentStore) probesSupportedCalls() []probesSupportedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.probesSupported)
}

func (f *fakeAgentStore) ProbeCapableAgents(context.Context, uuid.UUID) ([]agents.ProbeCapable, error) {
	return nil, nil
}

// intervalCall is one RecordHeartbeatInterval call: the serial and the
// stored interval (nil: not reported).
type intervalCall struct {
	serial   string
	interval *time.Duration
}

func (f *fakeAgentStore) RecordHeartbeatInterval(_ context.Context, serial string, interval *time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.intervals = append(f.intervals, intervalCall{serial, interval})
	return f.intervalErr
}

func (f *fakeAgentStore) intervalCalls() []intervalCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.intervals)
}
