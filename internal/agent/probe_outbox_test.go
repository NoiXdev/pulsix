package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/noixdev/pulsix/internal/agent/probes"
	"github.com/noixdev/pulsix/internal/pb/agentpb"
)

// outboxStream records what is sent and fails every send once err is set.
type outboxStream struct {
	mu   sync.Mutex
	sent []*agentpb.AgentMessage
	err  error
}

func (s *outboxStream) Send(m *agentpb.AgentMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	s.sent = append(s.sent, m)
	return nil
}

func (s *outboxStream) Recv() (*agentpb.ManagerMessage, error) { select {} }
func (s *outboxStream) CloseSend() error                       { return nil }
func (s *outboxStream) Context() context.Context               { return context.Background() }

func (s *outboxStream) failWith(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

func (s *outboxStream) sentMessages() []*agentpb.AgentMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*agentpb.AgentMessage(nil), s.sent...)
}

// rerouteRecorder is an outbox's reroute that records what it was handed
// and the order of events.
type rerouteRecorder struct {
	mu     sync.Mutex
	got    []probes.Result
	events []string
	// gate, when set, holds a reroute until it is closed.
	gate chan struct{}
}

func (r *rerouteRecorder) reroute(rest []probes.Result) {
	r.event("rerouting")
	if r.gate != nil {
		<-r.gate
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, rest...)
	r.events = append(r.events, "rerouted")
}

func (r *rerouteRecorder) event(e string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
}

func (r *rerouteRecorder) snapshot() ([]probes.Result, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]probes.Result(nil), r.got...), append([]string(nil), r.events...)
}

// outboxSender is a windowed sender with an outbox over a recording
// stream, its window shut by shut messages sent beforehand.
func outboxSender(t *testing.T, shut int, log *slog.Logger) (*streamSender, *outboxStream, *rerouteRecorder) {
	t.Helper()
	stream := &outboxStream{}
	rec := &rerouteRecorder{}
	s := windowedSender(stream, &manualTimer{}, log)
	s.outbox = newProbeOutbox(s, log, rec.reroute)
	for range shut {
		if err := s.send(heartbeatMsg()); err != nil {
			t.Fatal(err)
		}
	}
	return s, stream, rec
}

func items(results []*agentpb.ProbeResult) []string {
	out := make([]string, len(results))
	for i, r := range results {
		out[i] = r.GetItem()
	}
	return out
}

func resultItems(results []probes.Result) []string {
	out := make([]string, len(results))
	for i, r := range results {
		out[i] = r.Item
	}
	return out
}

func roundItems(from, to, n int) []string {
	var out []string
	for i := from; i < to; i++ {
		for j := range n {
			out = append(out, fmt.Sprintf("r%d-%d", i, j))
		}
	}
	return out
}

// TestWaitingProbeRoundsShareTheNextMessage: rounds put while the window
// is shut are queued at once (the sink returns) and go out together in
// the next message, in the order put.
func TestWaitingProbeRoundsShareTheNextMessage(t *testing.T) {
	s, stream, _ := outboxSender(t, probeAckWindow, slog.New(slog.DiscardHandler))
	now := time.Now()
	for i := range 10 {
		if n, err := s.queueProbeResults(smallRound(i, 5, now)); n != 5 || err != nil {
			t.Fatalf("put round %d = %d, %v; want 5, nil", i, n, err)
		}
	}
	if got := len(probeResultMessages(stream)); got != 0 {
		t.Fatalf("%d probe messages went out with the window shut", got)
	}
	s.acked()
	waitFor(t, routeWait, func() bool { return len(probeResultMessages(stream)) == 1 })
	got := items(probeResultMessages(stream)[0].GetResults())
	if want := roundItems(0, 10, 5); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("the message carries %v, want the ten rounds in order %v", got, want)
	}
}

// TestALoneProbeRoundGoesOutAtOnce: with the window open a round is not
// held back to wait for company.
func TestALoneProbeRoundGoesOutAtOnce(t *testing.T) {
	s, stream, _ := outboxSender(t, 0, slog.New(slog.DiscardHandler))
	if _, err := s.queueProbeResults(smallRound(0, 3, time.Now())); err != nil {
		t.Fatal(err)
	}
	waitFor(t, routeWait, func() bool { return len(probeResultMessages(stream)) == 1 })
	if n := len(probeResultMessages(stream)[0].GetResults()); n != 3 {
		t.Fatalf("the message carries %d results, want the round's 3", n)
	}
}

// TestTheProbeOutboxHoldsAtMostTwoMessages: once probeOutboxCap results
// wait, a put waits for room; an acknowledgement lets a full message out
// and the put through.
func TestTheProbeOutboxHoldsAtMostTwoMessages(t *testing.T) {
	s, stream, _ := outboxSender(t, probeAckWindow, slog.New(slog.DiscardHandler))
	now := time.Now()
	if n, err := s.queueProbeResults(smallRound(0, probeOutboxCap, now)); n != probeOutboxCap || err != nil {
		t.Fatalf("filling put = %d, %v", n, err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if n, err := s.queueProbeResults(smallRound(1, 5, now)); n != 5 || err != nil {
			t.Errorf("waiting put = %d, %v; want 5, nil", n, err)
		}
	}()
	waitFor(t, routeWait, func() bool { return s.outbox.puttersWaiting() == 1 })
	if q := s.outbox.queuedNow(); q != probeOutboxCap {
		t.Fatalf("%d results queued, want the cap %d", q, probeOutboxCap)
	}
	s.acked()
	select {
	case <-done:
	case <-time.After(routeWait):
		t.Fatal("the put did not get room after a message went out")
	}
	waitFor(t, routeWait, func() bool { return len(probeResultMessages(stream)) == 1 })
	if n := len(probeResultMessages(stream)[0].GetResults()); n != maxResultsPerMessage {
		t.Fatalf("the message carries %d results, want a full %d", n, maxResultsPerMessage)
	}
}

// TestAFailedOutboxHandsBackWhatItHeldFirst: a send that fails hands the
// message and everything queued back to the probe route, in order, and a
// put that meets the closed outbox returns its rest only afterwards.
func TestAFailedOutboxHandsBackWhatItHeldFirst(t *testing.T) {
	s, stream, rec := outboxSender(t, probeAckWindow, slog.New(slog.DiscardHandler))
	now := time.Now()
	for i := range 3 {
		if _, err := s.queueProbeResults(smallRound(i, 100, now)); err != nil {
			t.Fatal(err)
		}
	}
	rec.gate = make(chan struct{})
	stream.failWith(errors.New("stream is dead"))
	s.acked()
	waitFor(t, routeWait, func() bool { _, ev := rec.snapshot(); return len(ev) == 1 })

	late := make(chan struct{})
	go func() {
		defer close(late)
		n, err := s.queueProbeResults(smallRound(3, 5, now))
		rec.event("late put returned")
		if n != 0 || !errors.Is(err, errProbeOutboxClosed) || isEncodeFailure(err) {
			t.Errorf("put on the failed outbox = %d, %v; want 0 and errProbeOutboxClosed", n, err)
		}
	}()
	// Give the late put the chance to overtake the handing back; it must
	// wait for it instead.
	time.Sleep(20 * time.Millisecond)
	close(rec.gate)
	<-late
	got, events := rec.snapshot()
	if want := roundItems(0, 3, 100); strings.Join(resultItems(got), ",") != strings.Join(want, ",") {
		t.Fatalf("handed back %d results, want the three rounds' 300 in order", len(got))
	}
	if strings.Join(events, ",") != "rerouting,rerouted,late put returned" {
		t.Fatalf("events = %v", events)
	}
}

// TestAnUnencodableCoalescedMessageIsDropped: a message gRPC refuses to
// encode is dropped, logged, as a chunk is (backlog 7.52); what was
// queued behind it is handed back.
func TestAnUnencodableCoalescedMessageIsDropped(t *testing.T) {
	var logs bytes.Buffer
	s, stream, rec := outboxSender(t, probeAckWindow, slog.New(slog.NewTextHandler(&logs, nil)))
	now := time.Now()
	for i := range 2 {
		if _, err := s.queueProbeResults(smallRound(i, 150, now)); err != nil {
			t.Fatal(err)
		}
	}
	stream.failWith(status.Error(codes.Internal, "grpc: error while marshaling: string field contains invalid UTF-8"))
	s.acked()
	waitFor(t, routeWait, func() bool { _, ev := rec.snapshot(); return len(ev) == 2 })
	got, _ := rec.snapshot()
	if want := roundItems(1, 2, 150)[50:]; strings.Join(resultItems(got), ",") != strings.Join(want, ",") {
		t.Fatalf("handed back %d results, want round 1's last 100", len(got))
	}
	s.outbox.shutdown()
	if !strings.Contains(logs.String(), "could not be encoded") || !strings.Contains(logs.String(), "dropped=200") {
		t.Fatalf("log = %q, want the dropped message reported", logs.String())
	}
}

// TestAShutDownOutboxRefusesAtOnce: after the session's teardown a put
// queues nothing and returns, so its caller routes the round itself.
func TestAShutDownOutboxRefusesAtOnce(t *testing.T) {
	s, _, rec := outboxSender(t, 0, slog.New(slog.DiscardHandler))
	s.outbox.shutdown()
	n, err := s.queueProbeResults(smallRound(0, 5, time.Now()))
	if n != 0 || !errors.Is(err, errProbeOutboxClosed) {
		t.Fatalf("put after shutdown = %d, %v; want 0 and errProbeOutboxClosed", n, err)
	}
	if got, _ := rec.snapshot(); len(got) != 0 {
		t.Fatalf("a shut-down outbox handed back %d results", len(got))
	}
}
