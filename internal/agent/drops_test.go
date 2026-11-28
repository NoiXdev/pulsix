package agent

import (
	"sync"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/agent/checks"
	"github.com/noixdev/pulsix/internal/agent/probes"
	"github.com/noixdev/pulsix/internal/pb/agentpb"
)

// TestDropCounterLossEndsOnReconnect: the totals run from the counter's
// start; check drops between two reconnects form one loss whose span
// covers them all, and the first drop after a reconnect starts the next
// loss. Probe drops count apart and leave the loss alone; an eviction of
// nothing changes nothing (backlog 3.27).
func TestDropCounterLossEndsOnReconnect(t *testing.T) {
	start := time.Date(2026, 11, 28, 8, 0, 0, 0, time.UTC)
	c := newDropCounter(func() time.Time { return start }, func() time.Duration { return 0 })
	at := func(m int) time.Time { return start.Add(time.Duration(m) * time.Minute) }

	r := c.report()
	if r == nil || !r.GetSince().AsTime().Equal(start) || r.GetCheckResults() != 0 || r.GetProbeResults() != 0 || r.GetLastCheckLoss() != nil {
		t.Fatalf("fresh report = %v, want zero counts since %v and no loss", r, start)
	}

	c.checksDropped(checks.Evicted{})
	c.checksDropped(checks.Evicted{Aged: 3, Oldest: at(10), Newest: at(12)})
	c.checksDropped(checks.Evicted{Aged: 2, Oldest: at(13), Newest: at(14)})
	c.probesDropped(checks.Evicted{Aged: 1, OverCap: 4, Oldest: at(1), Newest: at(30)})
	r = c.report()
	if r.GetCheckResults() != 5 || r.GetProbeResults() != 5 {
		t.Fatalf("totals = %d check, %d probe; want 5 and 5", r.GetCheckResults(), r.GetProbeResults())
	}
	assertLoss(t, r.GetLastCheckLoss(), 5, at(10), at(14))

	// A reconnect ends the loss; it is still reported until the next one.
	c.reconnected()
	assertLoss(t, c.report().GetLastCheckLoss(), 5, at(10), at(14))
	c.checksDropped(checks.Evicted{Aged: 7, Oldest: at(40), Newest: at(41)})
	r = c.report()
	if r.GetCheckResults() != 12 {
		t.Fatalf("total = %d, want 12 (cumulative across losses)", r.GetCheckResults())
	}
	assertLoss(t, r.GetLastCheckLoss(), 7, at(40), at(41))
}

// TestDropCounterSinceFollowsTheCorrectedClock: the start is reported as
// the clock now minus the time the process has run (a monotonic reading),
// not as the wall clock captured at start, so an agent that started before
// its host's clock was set (no RTC, a stale saved clock, a resumed VM)
// reports its real start once the clock is corrected, not 1970.
func TestDropCounterSinceFollowsTheCorrectedClock(t *testing.T) {
	unsynced := time.Date(1970, 1, 1, 0, 0, 5, 0, time.UTC)
	now := unsynced
	var ran time.Duration
	c := newDropCounter(func() time.Time { return now }, func() time.Duration { return ran })
	if got := c.report().GetSince().AsTime(); !got.Equal(unsynced) {
		t.Fatalf("since before the clock is set = %v, want %v", got, unsynced)
	}
	// Two minutes later the clock is stepped to the real time.
	ran = 2 * time.Minute
	now = time.Date(2026, 11, 28, 9, 2, 0, 0, time.UTC)
	if got, want := c.report().GetSince().AsTime(), time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("since after the clock was set = %v, want %v", got, want)
	}
}

func assertLoss(t *testing.T, got *agentpb.ResultLoss, count uint64, oldest, newest time.Time) {
	t.Helper()
	if got == nil || got.GetCount() != count || !got.GetOldest().AsTime().Equal(oldest) || !got.GetNewest().AsTime().Equal(newest) {
		t.Fatalf("loss = %v, want %d from %v to %v", got, count, oldest, newest)
	}
}

// TestBufferOverflowIsCounted: what the check ring evicts while the agent
// is disconnected (handleResults' path) reaches the counter with the span
// of the dropped samples' own timestamps.
func TestBufferOverflowIsCounted(t *testing.T) {
	lt := newLoopTest(t)
	base := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	now := base
	lt.setNow(func() time.Time { return now })
	l := lt.newLoop()

	l.handleResults(manyResults(4, base))
	l.handleResults(manyResults(2, base.Add(time.Minute)))
	now = base.Add(bufferWindow + 2*time.Minute)
	l.handleResults(manyResults(1, now))

	r := l.drops.report()
	if r.GetCheckResults() != 6 || r.GetProbeResults() != 0 {
		t.Fatalf("counted %d check, %d probe results; want the 6 evicted check results", r.GetCheckResults(), r.GetProbeResults())
	}
	assertLoss(t, r.GetLastCheckLoss(), 6, base, base.Add(time.Minute))
}

// TestFailedReplayPutBackIsCounted: the put-back after a failed reconnect
// replay drops what aged past the window meanwhile (activateChecks'
// path); that is counted too, and the failed reconnect does not end the
// loss.
func TestFailedReplayPutBackIsCounted(t *testing.T) {
	lt := newLoopTest(t)
	base := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	now := base
	lt.setNow(func() time.Time { return now })
	l := lt.newLoop()
	n := 3 * maxResultsPerMessage
	l.buffer.Add(manyResults(n, base))
	now = base.Add(bufferWindow + time.Minute)

	if err := l.activateSender(newStreamSender(&chunkingStream{failAfter: 1})); err == nil {
		t.Fatal("a replay that hits a dead stream must fail the activation")
	}
	r := l.drops.report()
	if want := uint64(n - maxResultsPerMessage); r.GetCheckResults() != want {
		t.Fatalf("counted %d, want the %d put back past the window", r.GetCheckResults(), want)
	}
	assertLoss(t, r.GetLastCheckLoss(), uint64(n-maxResultsPerMessage), base, base)

	// Still disconnected: the next overflow extends the same loss.
	l.buffer.Add(manyResults(1, now))
	now = now.Add(bufferWindow + time.Minute)
	l.handleResults(manyResults(1, now))
	assertLoss(t, l.drops.report().GetLastCheckLoss(), uint64(n-maxResultsPerMessage)+1, base, base.Add(bufferWindow+time.Minute))
}

// TestProbeDropsAreCounted: the probe ring's evictions — over its cap or
// aged while disconnected, and on the put-back after a failed replay —
// count as probe results, apart from the host's own check results.
func TestProbeDropsAreCounted(t *testing.T) {
	lt := newLoopTest(t)
	base := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	now := base
	lt.setNow(func() time.Time { return now })
	l := lt.newLoop()
	one := manyProbeResults(1, base)[0]
	l.probeBuffer = checks.NewCappedRing(bufferWindow, 10*probeResultCost(one), probeResultCost, l.now,
		func(r probes.Result) time.Time { return r.At })
	for range 12 { // two over the cap
		now = now.Add(time.Second)
		l.handleProbeResults(manyProbeResults(1, now))
	}
	if r := l.drops.report(); r.GetProbeResults() != 2 || r.GetCheckResults() != 0 || r.GetLastCheckLoss() != nil {
		t.Fatalf("report = %v, want 2 probe results and no check loss", r)
	}

	// The put-back after a failed replay: the ten held results have aged
	// out by the time the reconnect fails, and are counted too.
	now = now.Add(bufferWindow + time.Minute)
	l.handleProbeResults(manyProbeResults(maxResultsPerMessage, now)) // ages the ten out
	if r := l.drops.report(); r.GetProbeResults() < 12 {
		t.Fatalf("probe results counted = %d, want the ten aged out as well", r.GetProbeResults())
	}
	before := l.drops.report().GetProbeResults()
	l.probeBuffer = checks.NewRing(bufferWindow, l.now, func(r probes.Result) time.Time { return r.At })
	l.handleProbeResults(manyProbeResults(2*maxResultsPerMessage, now))
	now = now.Add(bufferWindow + time.Minute)
	if err := l.activateSender(newStreamSender(&chunkingStream{failAfter: 1})); err == nil {
		t.Fatal("a probe replay that hits a dead stream must fail the activation")
	}
	if got := l.drops.report().GetProbeResults() - before; got != maxResultsPerMessage {
		t.Fatalf("put-back counted %d, want the %d unreplayed results", got, maxResultsPerMessage)
	}
}

// TestHeartbeatCarriesResultDrops: every heartbeat carries the report —
// from the first one on, zero included, since "nothing dropped" must not
// read as "not reported" — with the time the counter started.
func TestHeartbeatCarriesResultDrops(t *testing.T) {
	lt := newLoopTest(t)
	base := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	now := base
	lt.setNow(func() time.Time { return now })
	l := lt.newLoop()
	stream := &chunkingStream{}
	sender := newStreamSender(stream)
	heartbeat := func() *agentpb.Heartbeat {
		t.Helper()
		if err := l.sendHeartbeat(sender); err != nil {
			t.Fatal(err)
		}
		stream.mu.Lock()
		defer stream.mu.Unlock()
		return stream.sent[len(stream.sent)-1].GetHeartbeat()
	}

	hb := heartbeat()
	if d := hb.GetResultDrops(); d == nil || !d.GetSince().AsTime().Equal(base) || d.GetCheckResults() != 0 || d.GetLastCheckLoss() != nil {
		t.Fatalf("first heartbeat's drops = %v, want zero since %v", d, base)
	}
	l.handleResults(manyResults(3, base))
	now = base.Add(bufferWindow + time.Minute)
	l.handleResults(manyResults(1, now))
	if d := heartbeat().GetResultDrops(); d.GetCheckResults() != 3 || d.GetLastCheckLoss().GetCount() != 3 {
		t.Fatalf("heartbeat's drops after an overflow = %v, want 3", d)
	}
}

// TestDropCounterIsSafeAcrossGoroutines: in production check drops come
// from the scheduler's goroutines, probe drops from the runner's, the
// reconnect from the session and the report from the heartbeat, all at
// once. Under -race this pins that every piece of the counter's state
// stays behind its lock, and that no drop is lost on the way.
func TestDropCounterIsSafeAcrossGoroutines(t *testing.T) {
	start := time.Date(2026, 11, 28, 8, 0, 0, 0, time.UTC)
	c := newDropCounter(func() time.Time { return start }, func() time.Duration { return 0 })
	const workers, rounds = 8, 200
	e := checks.Evicted{Aged: 2, OverCap: 1, Oldest: start, Newest: start.Add(time.Minute)}
	var wg sync.WaitGroup
	for range workers {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for range rounds {
				c.checksDropped(e)
			}
		}()
		go func() {
			defer wg.Done()
			for range rounds {
				c.probesDropped(e)
			}
		}()
	}
	done := make(chan struct{})
	var readers sync.WaitGroup
	readers.Add(2)
	go func() {
		defer readers.Done()
		for {
			select {
			case <-done:
				return
			default:
				c.reconnected()
			}
		}
	}()
	go func() {
		defer readers.Done()
		for {
			select {
			case <-done:
				return
			default:
				if r := c.report(); r.GetLastCheckLoss() != nil && r.GetLastCheckLoss().GetCount() > r.GetCheckResults() {
					t.Errorf("a loss of %d exceeds the total %d", r.GetLastCheckLoss().GetCount(), r.GetCheckResults())
				}
			}
		}
	}()
	wg.Wait()
	close(done)
	readers.Wait()
	want := uint64(workers * rounds * 3)
	if r := c.report(); r.GetCheckResults() != want || r.GetProbeResults() != want {
		t.Fatalf("totals = %d check, %d probe; want %d each", r.GetCheckResults(), r.GetProbeResults(), want)
	}
}
