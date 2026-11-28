package probes

// Tests for how many rounds the runner holds while their results wait in
// the sink (backlog 3.138): the agent's sink waits on the probe route
// during a reconnect's replay and in the ack window under steady probe
// debt, and the runner must not keep starting rounds meanwhile.

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/probe"
	"github.com/noixdev/pulsix/internal/probeconfig"
)

// heldSink holds every round handed to it until open is called, counting
// the rounds it holds and the most it held at once.
type heldSink struct {
	mu      sync.Mutex
	held    int
	maxHeld int
	release chan struct{}
}

func newHeldSink() *heldSink { return &heldSink{release: make(chan struct{})} }

func (h *heldSink) add([]Result) {
	h.mu.Lock()
	h.held++
	h.maxHeld = max(h.maxHeld, h.held)
	h.mu.Unlock()
	<-h.release
	h.mu.Lock()
	h.held--
	h.mu.Unlock()
}

func (h *heldSink) open() { close(h.release) }

func (h *heldSink) holding() (now, most int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.held, h.maxHeld
}

// manySpecs is n slots on n targets, all probing every interval seconds.
func manySpecs(n int, interval int32) []probeconfig.Spec {
	out := make([]probeconfig.Spec, n)
	for i := range out {
		out[i] = spec(uuid.MustParse(fmt.Sprintf("00000000-0000-0000-0000-%012d", i+1)), "web", "tcp", interval)
	}
	return out
}

// TestAWaitingSinkBoundsTheRoundsInFlight (steady debt): a sink that does
// not return holds at most MaxRounds rounds, and the probes are called
// exactly that often however many intervals pass — MaxConcurrent of them
// probing while the first MaxConcurrent wait — instead of one round per
// slot per interval piling up behind the sink. At most MaxConcurrent
// probes still run at once.
func TestAWaitingSinkBoundsTheRoundsInFlight(t *testing.T) {
	t.Parallel()
	b := newBlockingProbe(false, up("tcp"))
	r, clock, tickers := newTestRunner(probe.Registry{"tcp": b.fn("tcp")})
	r.Apply(manySpecs(20, 10))
	h := newHeldSink()
	done := make(chan struct{})
	runCtx, stop := context.WithCancel(t.Context())
	go func() { r.Run(runCtx, h.add); close(done) }()
	waitFor(t, func() bool { return len(tickers.all()) == 1 })
	tk := tickers.all()[0]

	clock.advance(10 * time.Second)
	tk.c <- clock.Now()
	waitFor(t, func() bool { n, _ := h.holding(); return n >= MaxRounds })
	// Ten more intervals pass with every held round still waiting; the
	// last tick only makes sure the one before it was dispatched.
	for range 10 {
		clock.advance(10 * time.Second)
		tk.c <- clock.Now()
	}
	tk.c <- clock.Now()

	if n := b.callCount(); n != MaxRounds {
		t.Errorf("%d rounds started while the sink waited, want %d", n, MaxRounds)
	}
	if _, most := h.holding(); most > MaxRounds {
		t.Errorf("the sink held %d rounds at once, want at most %d", most, MaxRounds)
	}
	if m := b.max(); m > MaxConcurrent {
		t.Errorf("%d probes ran at once, want at most %d", m, MaxConcurrent)
	}

	h.open()
	stop()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after its held rounds were delivered")
	}
}

// TestASlotWhoseResultsWaitSkipsTheRoundsItMissed: a slot whose results
// still wait is not started again; once they are delivered it runs once,
// not once per missed interval, and its next round is one interval later.
func TestASlotWhoseResultsWaitSkipsTheRoundsItMissed(t *testing.T) {
	t.Parallel()
	b := newBlockingProbe(false, up("tcp"))
	r, clock, _ := newTestRunner(probe.Registry{"tcp": b.fn("tcp")})
	start := clock.Now()
	r.Apply([]probeconfig.Spec{spec(targetA, "web", "tcp", 10)})
	due := start.Add(firstOffset(targetA, "web", 10*time.Second))
	h := newHeldSink()
	ctx := t.Context()

	clock.set(due)
	r.dispatch(ctx, h.add)
	waitFor(t, func() bool { n, _ := h.holding(); return n == 1 })
	for range 3 {
		clock.advance(10 * time.Second)
		r.dispatch(ctx, h.add)
	}
	h.open()
	r.wg.Wait()
	if n := b.callCount(); n != 1 {
		t.Fatalf("the slot ran %d times while its results waited, want 1", n)
	}

	// Delivered: it runs once at once, then one interval later.
	r.dispatch(ctx, h.add)
	r.dispatch(ctx, h.add)
	r.wg.Wait()
	if n := b.callCount(); n != 2 {
		t.Fatalf("the slot ran %d times after delivery, want 2 (once for the missed rounds)", n)
	}
	clock.advance(10*time.Second - time.Nanosecond)
	r.dispatch(ctx, h.add)
	r.wg.Wait()
	if n := b.callCount(); n != 2 {
		t.Fatalf("the slot ran again before an interval passed (%d calls)", n)
	}
	clock.advance(time.Nanosecond)
	r.dispatch(ctx, h.add)
	r.wg.Wait()
	if n := b.callCount(); n != 3 {
		t.Fatalf("the slot ran %d times one interval after catching up, want 3", n)
	}
}

// lockedBuffer is a log destination the runner's goroutines write to.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) lines(substr string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, line := range strings.Split(l.b.String(), "\n") {
		if strings.Contains(line, substr) {
			out = append(out, line)
		}
	}
	return out
}

// TestSkippedRoundsAreLoggedAtMostOncePerPeriod: every delivery takes 25 s
// of a 10 s interval, so each round after the first runs 15 s late and
// one round is skipped. The first skip is logged at once with the longest
// delivery wait; the next ones only once throttleLogEvery has passed,
// summed. A round on time logs nothing.
func TestSkippedRoundsAreLoggedAtMostOncePerPeriod(t *testing.T) {
	t.Parallel()
	b := newBlockingProbe(false, up("tcp"))
	clock := newFakeClock()
	logs := &lockedBuffer{}
	r := NewRunner(Deps{
		Registry: probe.Registry{"tcp": b.fn("tcp")}, Now: clock.Now,
		Ticker: (&fakeTickers{}).factory, Log: slog.New(slog.NewTextHandler(logs, nil)),
	})
	start := clock.Now()
	r.Apply([]probeconfig.Spec{spec(targetA, "web", "tcp", 10)})
	slowSink := func([]Result) { clock.advance(25 * time.Second) }
	ctx := t.Context()
	const marker = "probe rounds skipped"

	clock.set(start.Add(firstOffset(targetA, "web", 10*time.Second)))
	r.dispatch(ctx, slowSink) // on time
	r.wg.Wait()
	if got := logs.lines(marker); len(got) != 0 {
		t.Fatalf("a round on time logged a skip: %q", got)
	}
	r.dispatch(ctx, slowSink) // 15 s late: logged at once
	r.wg.Wait()
	got := logs.lines(marker)
	if len(got) != 1 || !strings.Contains(got[0], "skipped_rounds=1") || !strings.Contains(got[0], "slots=1") ||
		!strings.Contains(got[0], "longest_delivery_wait=25s") {
		t.Fatalf("first skip logged as %q, want one line with skipped_rounds=1 slots=1 longest_delivery_wait=25s", got)
	}
	r.dispatch(ctx, slowSink) // 25 s after the line: held back
	r.wg.Wait()
	r.dispatch(ctx, slowSink) // 50 s after: held back
	r.wg.Wait()
	if got := logs.lines(marker); len(got) != 1 {
		t.Fatalf("%d skip lines within a minute, want 1: %q", len(got), got)
	}
	r.dispatch(ctx, slowSink) // 75 s after: the three skips since
	r.wg.Wait()
	got = logs.lines(marker)
	if len(got) != 2 || !strings.Contains(got[1], "skipped_rounds=3") {
		t.Fatalf("skip lines = %q, want a second one covering skipped_rounds=3", got)
	}
}
