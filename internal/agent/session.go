// The stream session: one AgentStream held open — facts at start, an
// immediate heartbeat (so the configuration version reaches the manager
// without waiting for the first tick), heartbeats on the heartbeat
// ticker, a re-assert heartbeat on the shorter config-interval ticker,
// facts again on the facts ticker, manager messages (acknowledgements
// and configuration pushes) consumed until the stream ends. A failed
// session is the caller's reconnect-and-backoff signal; a clean end (the
// manager closing its side, the renewal window opening, or shutdown) is
// nil.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/noixdev/pulsix/internal/agent/checks"
	"github.com/noixdev/pulsix/internal/agent/probes"
	"github.com/noixdev/pulsix/internal/pb/agentpb"
)

// maxResultsPerMessage caps how many results one CheckResults message
// carries — both a reconnect's replay of the disconnect buffer
// (internal/agent/checks.Buffer) and a single Collect's live output.
// The number is the design's own "Sample delivery" count threshold
// rather than a new one.
//
// It is a correctness bound on both paths, not merely a tidiness one.
// The manager refuses a CheckResults message over
// internal/checks.MaxObservationsPerBatch (1000) with InvalidArgument,
// and that refusal ends the RPC — so an unsplit batch from a host the
// disk plugin fans out far enough on (three metrics per mount) would be
// refused, the stream would drop, the agent would reconnect and send the
// identical batch, for ever. 200 sits five times under that bound, which
// is the headroom that makes the manager's limit unreachable for any
// agent that behaves. The relation itself — not the factor, the direction
// — is pinned by TestMaxResultsPerMessageStaysUnderTheIngestBound; before
// that existed, raising this to 1001 left the whole package green.
const maxResultsPerMessage = 200

// streamSender serializes every outbound message on one AgentStream.
// gRPC forbids two goroutines calling SendMsg on the same stream
// concurrently; once the scheduler's own per-check goroutines can push
// CheckResults asynchronously alongside this session's own heartbeat and
// facts sends, a shared mutex is the only thing keeping that promise —
// the same rule agentapi's trackedStream exists to keep on the other end
// of this same connection.
//
// window, when set, holds probe results messages back while the manager
// has not acknowledged probeAckWindow messages (backlog 3.136); every
// other message only counts into it. Only a session whose receive side
// counts the acknowledgements sets it (windowProbes): a bare sender never
// waits.
type streamSender struct {
	mu     sync.Mutex
	stream Stream
	window *ackWindow
	// outbox, when set, coalesces live probe rounds into the messages the
	// window lets out (backlog 3.139, probe_outbox.go); set with window.
	outbox *probeOutbox
}

func newStreamSender(stream Stream) *streamSender { return &streamSender{stream: stream} }

// windowProbes turns the ack window on; call it before the first send.
func (s *streamSender) windowProbes(w *ackWindow) { s.window = w }

func (s *streamSender) send(msg *agentpb.AgentMessage) error {
	if s.window != nil {
		// Counted before it goes out, so its acknowledgement can never
		// arrive first.
		s.window.sent()
	}
	return s.sendNow(msg)
}

// sendProbe sends a probe results message once the ack window has room;
// it fails, unsent, when the stream ends while it waits.
func (s *streamSender) sendProbe(msg *agentpb.AgentMessage) error {
	if s.window != nil {
		if err := s.window.reserve(s.stream.Context()); err != nil {
			return err
		}
	}
	return s.sendNow(msg)
}

func (s *streamSender) sendNow(msg *agentpb.AgentMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stream.Send(msg)
}

// acked counts one acknowledgement from the manager into the window.
func (s *streamSender) acked() {
	if s.window != nil {
		s.window.acked()
	}
}

// closeSend ends the send side under the same mutex every other send-side
// call takes (backlog 1.37). gRPC permits one goroutine sending and
// another receiving on a stream, but never two touching the send side at
// once — and closing is a send-side call. The session loop used to invoke
// CloseSend straight on the stream while the check scheduler's goroutines
// were still sending results through this sender, which the race detector
// caught in CI on an e2e run and not on the two either side of it.
//
// Calling it twice is safe and expected: several teardown paths reach for
// it, and gRPC's own CloseSend is idempotent.
//
// The two renewal exits close before cancelling, deliberately — the
// manager should see a clean half-close, not an aborted stream — so this
// can wait on a send that is still in flight. That is not a new hazard:
// the lock is only ever held for one stream.Send, which every other
// sender already waits on, and the stream's own context bounds it. The
// alternative, closing without the lock, is the race this exists to
// remove, and a data race on a gRPC stream is undefined behaviour rather
// than a slow path.
func (s *streamSender) closeSend() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stream.CloseSend()
}

// sendResults renders one batch of the scheduler's Results into a single
// CheckResults message — one message per batch, never one per metric, so
// a host running several checks does not turn into a message per host per
// metric per interval ("Sample delivery").
func (s *streamSender) sendResults(results []checks.Result) error {
	return s.send(&agentpb.AgentMessage{Body: &agentpb.AgentMessage_CheckResults{
		CheckResults: &agentpb.CheckResults{Results: toCheckResultProtos(results)},
	}})
}

// sendResultsChunked sends results as one or more CheckResults messages
// of at most maxResultsPerMessage each, and reports how many results
// actually went out: all of them on success, everything before the
// failing chunk otherwise. Both senders — the reconnect replay and the
// live scheduler sink — go through it, so neither can produce a message
// the manager's ingest contract would refuse.
func (s *streamSender) sendResultsChunked(results []checks.Result) (sent int, err error) {
	return sendChunked(results, s.sendResults)
}

// sendChunked sends items through send in chunks of at most
// maxResultsPerMessage and reports how many went out: all of them on
// success, everything before the failing chunk otherwise. Check results
// and probe results (probes_wiring.go) both chunk through it.
func sendChunked[T any](items []T, send func([]T) error) (sent int, err error) {
	for sent < len(items) {
		n := min(len(items)-sent, maxResultsPerMessage)
		if err := send(items[sent : sent+n]); err != nil {
			return sent, err
		}
		sent += n
	}
	return sent, nil
}

func toCheckResultProtos(results []checks.Result) []*agentpb.CheckResult {
	out := make([]*agentpb.CheckResult, 0, len(results))
	for _, r := range results {
		cr := &agentpb.CheckResult{
			CheckKey: r.CheckKey,
			Item:     r.Item,
			Metric:   r.Metric,
			At:       timestamppb.New(r.At),
		}
		switch {
		case r.Value != nil:
			cr.Observation = &agentpb.CheckResult_Value{Value: *r.Value}
		case r.Label != nil:
			cr.Observation = &agentpb.CheckResult_Label{Label: *r.Label}
		case r.Err != "":
			// An error may quote a file name in the wrong encoding; gRPC
			// cannot encode that, and the message stays useful with a
			// replacement rune where the bytes were.
			cr.Observation = &agentpb.CheckResult_Error{Error: strings.ToValidUTF8(r.Err, "\uFFFD")}
		}
		out = append(out, cr)
	}
	return out
}

// streamSession holds one AgentStream open: facts at start, an immediate
// heartbeat, then heartbeats/config-reasserts/facts on their own tickers,
// manager messages consumed until the stream ends. It returns a non-nil
// error only for a failed session (the caller reconnects with backoff); a
// clean end (the manager closing its side, or the renewal window
// opening) returns nil.
func (l *Loop) streamSession(ctx context.Context, id *Identity) error {
	conn, err := l.dial.DialAgent(ctx, id)
	if err != nil {
		return fmt.Errorf("dial manager: %w", err)
	}
	defer func() { _ = conn.Close() }()
	// The session's own context: cancelling it unblocks the receive loop
	// when the send side ends the session first — and it is the context
	// the RPC itself runs on, so it must exist BEFORE the stream opens.
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	l.status.setIdentity(id)
	stream, err := conn.AgentStream(streamCtx)
	if err != nil {
		return fmt.Errorf("open agent stream: %w", err)
	}
	sender := newStreamSender(stream)
	// Probe results wait for the manager's acknowledgements, which the
	// receive goroutine below counts (backlog 3.136).
	sender.windowProbes(newAckWindow(l.ackTimer, l.log))
	// Live probe rounds that wait for the window share its next message
	// (backlog 3.139).
	sender.outbox = newProbeOutbox(sender, l.log, func(rest []probes.Result) { l.rerouteProbeResults(sender, rest) })
	recvErr := make(chan error, 1)
	go func() { recvErr <- l.consumeManagerMessages(stream, sender) }()

	// Facts at start: the manager derives the os/arch/virt automatic
	// tags from them, so they land before the first heartbeat.
	if err := l.pushFacts(streamCtx, sender); err != nil {
		cancel()
		l.drainRecv(recvErr)
		if ctx.Err() != nil {
			return nil
		}
		return err
	}

	// Replay whatever the check buffer accumulated, in order, with its
	// original timestamps, before this session starts routing newly
	// collected check results — the whole point of buffering ("Sample
	// delivery"). This also makes sender the live destination of check
	// results and inventories; the drain, the replay and the install
	// happen under the check route's lock, the lock under which the sink
	// decides to buffer and buffers, so no result can land in a drained
	// ring and sit there undelivered until the NEXT reconnect
	// (activateChecks, routeResults).
	if err := l.activateChecks(sender); err != nil {
		cancel()
		l.drainRecv(recvErr)
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	// The probe ring is replayed beside the session (backlog 3.136): at
	// the manager's pacing a full ring takes most of a minute, and the
	// first heartbeat and live check results must not wait for it. Its
	// own route's lock keeps live probe results behind it, in order. The
	// teardown ends the stream first, which ends the replay, and waits
	// for it before it takes the routes down.
	probeReplayErr := make(chan error, 1)
	probeReplayDone := make(chan struct{})
	go func() {
		defer close(probeReplayDone)
		if err := l.activateProbes(sender); err != nil {
			probeReplayErr <- err
		}
	}()
	defer func() {
		cancel()
		<-probeReplayDone
		// The outbox's pump hands what the ended stream did not take back
		// to the probe route while this sender is still installed, so it
		// goes into the ring (backlog 3.139).
		sender.outbox.shutdown()
		l.deactivateSender(sender)
	}()

	// The configuration version reaches the manager before anything else
	// in the steady-state exchange — a push missed during the disconnect
	// is repaired as soon as the manager sees this heartbeat, rather than
	// waiting out a full heartbeat or config interval first
	// ("Configuration delivery": "the agent reports its version before
	// anything else").
	if err := l.sendHeartbeat(sender); err != nil {
		cancel()
		l.drainRecv(recvErr)
		return fmt.Errorf("send heartbeat: %w", err)
	}

	hb := l.ticker(l.cfg.HeartbeatInterval)
	defer hb.Stop()
	factsTick := l.ticker(l.cfg.FactsInterval)
	defer factsTick.Stop()
	// The config-interval re-assert exists for ONE arrangement: a
	// configuration interval shorter than the heartbeat interval. The
	// version rides every heartbeat, so when the heartbeat is already at
	// least as frequent (the production defaults — 30 s heartbeat, 60 s
	// config — and anything an operator sets that way), this ticker's
	// heartbeat is pure duplicate. It is not free duplicate either: the
	// manager resolves the whole organization's definitions, groups and
	// per-group selector expansions on every heartbeat it receives, so
	// one heartbeat in three used to buy one organization-wide resolve in
	// three for nothing. A nil channel blocks for ever, which is exactly
	// what the select below should do with a re-assert that cannot beat
	// the heartbeat to the manager.
	var configC <-chan time.Time
	if l.cfg.ConfigInterval < l.cfg.HeartbeatInterval {
		configTick := l.ticker(l.cfg.ConfigInterval)
		defer configTick.Stop()
		configC = configTick.C()
	}

	for {
		select {
		case <-ctx.Done():
			cancel()
			l.drainRecv(recvErr)
			_ = sender.closeSend()
			return nil
		case <-hb.C():
			if id.NeedsRenewal(l.now()) {
				// Renewal due while the stream runs: end the session
				// cleanly (the manager sees a normal send close) — the
				// outer loop renews and reconnects with the fresh
				// certificate.
				_ = sender.closeSend()
				cancel()
				l.drainRecv(recvErr)
				return nil
			}
			if err := l.sendHeartbeat(sender); err != nil {
				cancel()
				l.drainRecv(recvErr)
				return fmt.Errorf("send heartbeat: %w", err)
			}
		case <-configC:
			// Only ever reached when PULSIX_CONFIG_INTERVAL is shorter
			// than the heartbeat interval (see configC above): the extra
			// heartbeat exists purely to keep the manager's convergence
			// check from waiting out a much longer heartbeat cadence.
			if id.NeedsRenewal(l.now()) {
				_ = sender.closeSend()
				cancel()
				l.drainRecv(recvErr)
				return nil
			}
			if err := l.sendHeartbeat(sender); err != nil {
				cancel()
				l.drainRecv(recvErr)
				return fmt.Errorf("send config re-assert heartbeat: %w", err)
			}
		case <-factsTick.C():
			if err := l.pushFacts(streamCtx, sender); err != nil {
				cancel()
				l.drainRecv(recvErr)
				return fmt.Errorf("push facts: %w", err)
			}
		case err := <-probeReplayErr:
			if stream.Context().Err() != nil && ctx.Err() == nil {
				// The stream ended underneath the replay (its context
				// ends with the RPC); why it ended — a clean close, a
				// revocation — is the receive side's to report, not the
				// replay's "context canceled" (review M1).
				select {
				case rerr := <-recvErr:
					cancel()
					return rerr
				case <-time.After(streamDrainWit):
				}
			}
			cancel()
			l.drainRecv(recvErr)
			if ctx.Err() != nil {
				return nil
			}
			return err
		case err := <-recvErr:
			if ctx.Err() != nil {
				// A genuine race, not a stream fault: streamCtx is
				// derived from ctx (so the receive goroutine's own
				// Recv() unblocks the instant the OUTER ctx is
				// cancelled, independently of this select noticing
				// <-ctx.Done() itself), and Go's select picks
				// pseudo-randomly among whichever cases are ready —
				// this one can win instead of ctx.Done()'s own case on
				// any shutdown. Both must reach the identical outcome
				// (a clean end, the stream closed) regardless of which
				// one fires, or a shutdown would non-deterministically
				// sometimes skip CloseSend. No drainRecv here: the
				// receive goroutine already returned (that is exactly
				// how err reached this case), so there is nothing left
				// to wait for.
				cancel()
				_ = sender.closeSend()
				return nil
			}
			// nil is a clean end (the manager closed its side): the
			// caller reconnects without backoff; anything else is the
			// failure it carries.
			return err
		}
	}
}

// sendHeartbeat sends the agent's build version and the scheduler's
// currently-applied configuration version — what agentapi's
// processHeartbeat compares against the set it resolves, to decide
// whether to push — the secrets file's names and state, never a field,
// and the local checks running from it with the problems of those that
// do not. Asking the watcher here is also what makes it read the file
// again, at most once a minute, and its local checks and probe policy are
// applied before they are reported.
func (l *Loop) sendHeartbeat(sender *streamSender) error {
	set, state := l.lookAndApplyLocal()
	shadowed := l.scheduler.Shadowed()
	hb := &agentpb.Heartbeat{
		Version:            l.cfg.Version,
		ConfigVersion:      l.scheduler.Version(),
		SecretNames:        set.Names(),
		SecretsState:       reportedSecretsState(state),
		LocalChecks:        runningLocalChecks(set.LocalChecks(), shadowed),
		LocalCheckProblems: localCheckProblems(set.LocalCheckProblems(), shadowed),
		// Every platform the agent builds for runs the synthetic
		// probes; one that cannot run somewhere (unprivileged ICMP)
		// reports its own errors, as on the manager. Only the host's
		// own agent.yaml turns them off (backlog 3.82).
		ProbesSupported:    l.probes.Enabled(),
		ProbeConfigVersion: l.probes.Version(),
		// Whether the local status page is on and where; never its
		// address, port or token (backlog 3.132).
		StatusPage: statusPageMode(l.statusPage.Mode()),
		// What the disconnect rings dropped since the agent started
		// (backlog 3.27); zero counts included.
		ResultDrops: l.drops.report(),
	}
	if err := sender.send(&agentpb.AgentMessage{Body: &agentpb.AgentMessage_Heartbeat{Heartbeat: hb}}); err != nil {
		return err
	}
	l.status.sentHeartbeat(l.now(), hb)
	return nil
}

// activateChecks drains the check buffer and replays it over sender,
// sends the inventories kept while disconnected, and makes sender the
// live destination of check results and inventories — all under the
// check route's lock. That is only half of what keeps a result from being
// left in a ring the activation already drained, with a live sender in
// front of it until the next reconnect: the other half is routeResults
// deciding to buffer and buffering under the same lock (backlog 3.80).
// Together, every result is either in the ring before the drain, and
// replayed here, or routed after the install, and sent live. A sink that
// routes while this runs waits on the lock for the replay.
func (l *Loop) activateChecks(sender *streamSender) error {
	l.checkRoute.mu.Lock()
	defer l.checkRoute.mu.Unlock()
	pending := l.buffer.Drain()
	if sent, err := sender.sendResultsChunked(pending); err != nil {
		// Only what did NOT go out goes back: the chunks already
		// delivered must not be replayed again on the next reconnect,
		// and a chunk this agent cannot encode at all is dropped rather
		// than replayed into the same failure on every reconnect
		// (unsentAfter).
		//
		// The put-back can itself drop: Drain evicts nothing, so a ring
		// drained after a long outage carries results that have since
		// aged past the window, and Add evicts them on the way back in.
		// Those samples are gone for good, and a gap in a graph must have
		// a cause somebody can read — the same reason handleResults logs
		// its own overflow; both are counted for the heartbeat too, which
		// puts them on the host page (backlog 3.27).
		e := l.buffer.Put(unsentAfter(l.log, "check results", pending, sent, err))
		if dropped := e.Aged + e.OverCap; dropped > 0 {
			l.drops.checksDropped(e)
			l.log.Warn("check results aged out of the buffer while a reconnect replay failed; samples dropped",
				"dropped", dropped, "replayed", sent, "err", err)
		}
		return fmt.Errorf("replay buffered check results: %w", err)
	}
	// The latest inventories follow the results they describe.
	if err := l.replayInventory(sender); err != nil {
		return fmt.Errorf("replay inventories: %w", err)
	}
	if l.beforeInstall != nil {
		l.beforeInstall(&l.checkRoute)
	}
	l.checkRoute.sender = sender
	// The ring is replayed: a later drop is another outage's loss.
	l.drops.reconnected()
	l.status.connected(tptr(l.now()))
	return nil
}

// activateProbes is activateChecks for probe results (probes_wiring.go):
// it drains the probe ring and replays it over sender, then makes sender
// the live destination of probe results, all under the probe route's
// lock, by the same rules. The replay waits for the manager's
// acknowledgements (the ack window) and so lasts as long as the manager
// paces it; live probe results wait behind it on the lock, which keeps
// them in order after the replayed ones. A failure installs nothing.
func (l *Loop) activateProbes(sender *streamSender) error {
	l.probeRoute.mu.Lock()
	defer l.probeRoute.mu.Unlock()
	if err := l.replayProbeResults(sender); err != nil {
		return fmt.Errorf("replay buffered probe results: %w", err)
	}
	if l.beforeInstall != nil {
		l.beforeInstall(&l.probeRoute)
	}
	l.probeRoute.sender = sender
	return nil
}

// deactivateSender clears sender as the live destination of both routes
// — called as the session ends, so results produced after this point fall
// back to their rings until the next reconnect activates a fresh sender.
// The identity check guards against a session that never successfully
// activated a route clearing a DIFFERENT, already-active sender that a
// concurrent reconnect may have installed.
func (l *Loop) deactivateSender(sender *streamSender) {
	l.checkRoute.mu.Lock()
	if l.checkRoute.sender == sender {
		l.checkRoute.sender = nil
		l.status.connected(nil)
	}
	l.checkRoute.mu.Unlock()
	l.probeRoute.mu.Lock()
	if l.probeRoute.sender == sender {
		l.probeRoute.sender = nil
	}
	l.probeRoute.mu.Unlock()
}

// handleResults is the scheduler's sink: it replaces secret values
// (redact.go) and routes one completed check's
// results to the current session's sender, or, when no stream is up (or
// the send just failed and no newer stream is live), to the disconnect
// buffer (routeResults). This is the one function called from the
// scheduler's own per-check goroutines, never from the session's main
// select loop.
func (l *Loop) handleResults(results []checks.Result) {
	results = l.validUTF8Results(l.redactResults(results))
	if len(results) == 0 {
		return
	}
	l.status.checkResults(results)
	routeResults(l, &l.checkRoute, "check results", results, (*streamSender).sendResultsChunked, func(rest []checks.Result) {
		e := l.buffer.Put(rest)
		if dropped := e.Aged + e.OverCap; dropped > 0 {
			l.drops.checksDropped(e)
			l.log.Warn("check result buffer overflowed while disconnected; oldest samples dropped",
				"dropped", dropped)
		}
	})
}

// unsentAfter returns what of results goes back to the disconnect buffer
// after sendChunked delivered sent of them and then failed with
// err: everything after the delivered chunks, except when the failing
// chunk could not be encoded at all (backlog 7.52). A result carrying a
// string that is not valid UTF-8 makes gRPC refuse the whole message on
// this side, before anything reaches the wire, and finish the stream; put
// back, that chunk fails every later replay the same way, so the session
// never reaches its heartbeat again and the buffer only grows. That chunk
// alone is dropped, and logged, since it is a gap somebody may need to
// explain; the results after it are buffered as for any other failure.
// kind names the message in that log line ("check results", "probe
// results").
func unsentAfter[T any](log *slog.Logger, kind string, results []T, sent int, err error) []T {
	rest := results[sent:]
	if !isEncodeFailure(err) {
		return rest
	}
	n := min(len(rest), maxResultsPerMessage)
	log.Warn("a "+kind+" message could not be encoded and its results were dropped; "+
		"a result carries text that is not valid UTF-8",
		"dropped", n, "err", err)
	return rest[n:]
}

// isEncodeFailure reports whether err is gRPC refusing to marshal the
// outgoing message on the client side ("grpc: error while marshaling",
// codes.Internal), as opposed to the stream failing underneath it. Any
// other error, Internal ones included, leaves the message deliverable on
// the next stream.
func isEncodeFailure(err error) bool {
	st, ok := status.FromError(err)
	return ok && st.Code() == codes.Internal && strings.Contains(st.Message(), "marshal")
}

// consumeManagerMessages reads the manager's messages until the stream
// ends: an acknowledgement carries no payload to apply (its arrival is
// the confirmation, counted into sender's ack window); a CheckConfig, when present, is applied to the
// scheduler, and a ProbeConfig to the probe runner (probes_wiring.go).
// Ack, CheckConfig and ProbeConfig are independent fields on the wire (the
// proto's documented fallback, since ManagerMessage could not become a
// oneof without breaking compatibility) — this tests for each one's
// presence and never switches on which arm is set.
func (l *Loop) consumeManagerMessages(stream Stream, sender *streamSender) error {
	for {
		m, err := stream.Recv()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if m.GetAck() {
			sender.acked()
		}
		l.status.contact(l.now(), m.GetAgentNames())
		if pc := m.GetProbeConfig(); pc != nil {
			l.applyProbeConfig(pc)
		}
		if cc := m.GetCheckConfig(); cc != nil {
			if unrunnable := l.scheduler.Apply(l.decodeCheckConfig(cc)); len(unrunnable) > 0 {
				// The scheduler has no logger of its own, and a check
				// that silently does nothing for ever is exactly what an
				// operator needs to be able to find. The version is not
				// reported as converged either (Scheduler.Apply), so the
				// manager keeps pushing until the set is runnable.
				l.log.Warn("check configuration push named plugins this agent build does not have; "+
					"those checks are not running and this configuration is not reported as converged",
					"keys", unrunnable, "version", cc.GetVersion())
			}
		}
	}
}

// decodeCheckConfig renders the wire CheckConfig into the scheduler's own
// Config, decoding each check's canonical params JSON back into a
// map[string]any. A check whose params fail to decode (never expected
// from a well-behaved manager — checkConfigFor only ever emits what its
// own canonicalParamsJSON produced) is skipped rather than losing the
// whole push: running most of the set beats running none of it.
//
// What such a push does NOT get is its version. The manager stamps one
// over the FULL set it intends, so echoing it back while running less
// would tell processHeartbeat this agent has converged, and it would
// never push again — permanent divergence, not the self-healing
// convergence the delivery design rests on. An empty version is what an
// agent that has never converged reports, and it makes the manager answer
// every heartbeat until the configuration is one this agent can decode.
func (l *Loop) decodeCheckConfig(cc *agentpb.CheckConfig) checks.Config {
	specs := make([]checks.Spec, 0, len(cc.GetChecks()))
	complete := true
	for _, cs := range cc.GetChecks() {
		params, err := decodeParamsJSON(cs.GetParamsJson())
		if err != nil {
			l.log.Warn("check configuration push carried unparsable params; skipping this check, "+
				"and this configuration is not reported as converged",
				"key", cs.GetKey(), "plugin", cs.GetPlugin(), "version", cc.GetVersion(), "err", err)
			complete = false
			continue
		}
		specs = append(specs, checks.Spec{
			Key:      cs.GetKey(),
			Plugin:   cs.GetPlugin(),
			Params:   params,
			Interval: time.Duration(cs.GetIntervalSeconds()) * time.Second,
		})
	}
	if !complete {
		return checks.Config{Checks: specs}
	}
	return checks.Config{Version: cc.GetVersion(), Checks: specs}
}

// decodeParamsJSON parses a CheckSpec's canonical params_json back into a
// map[string]any; "" and "{}" both decode to a nil map, matching how an
// empty params map already reads on the agent side (checks.ParamStrings treats
// an absent key exactly like a nil one).
func decodeParamsJSON(raw string) (map[string]any, error) {
	if raw == "" || raw == "{}" {
		return nil, nil
	}
	var params map[string]any
	if err := json.Unmarshal([]byte(raw), &params); err != nil {
		return nil, err
	}
	return params, nil
}

// pushFacts collects the host's facts and pushes them, with the agent's
// heartbeat interval: the facts open every stream, so the manager sizes
// the agent's online window from it before anything else arrives (backlog
// 3.58). A collection error is advisory — whatever map came back is still
// pushed, because one probe hiccup must not blind the manager to the whole
// host; only a dead context (shutdown) fails outright.
func (l *Loop) pushFacts(ctx context.Context, sender *streamSender) error {
	facts, err := l.facts.Collect(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		l.log.WarnContext(ctx, "collecting host facts failed; pushing what was collected", "err", err)
	}
	facts = redactFacts(l.redactor(), facts)
	if err := sender.send(&agentpb.AgentMessage{Body: &agentpb.AgentMessage_Facts{
		Facts: &agentpb.Facts{Values: facts, HeartbeatIntervalSeconds: reportedHeartbeatInterval(l.cfg.HeartbeatInterval)},
	}}); err != nil {
		return fmt.Errorf("send facts: %w", err)
	}
	l.status.sentFacts(l.now(), facts)
	return nil
}

// reportedHeartbeatInterval is the heartbeat interval as the facts carry
// it (backlog 3.58): whole seconds, rounded up, so the manager's online
// window built from it is never narrower than the agent's real cadence.
func reportedHeartbeatInterval(d time.Duration) int32 {
	return int32((d + time.Second - 1) / time.Second)
}

// wallTicker is the production ticker: a time.Ticker.
type wallTicker struct{ t *time.Ticker }

// newWallTicker is the tickerFactory the binary uses; tests inject one
// they drive themselves.
func newWallTicker(d time.Duration) Ticker { return &wallTicker{t: time.NewTicker(d)} }

func (w *wallTicker) C() <-chan time.Time { return w.t.C }
func (w *wallTicker) Stop()               { w.t.Stop() }
