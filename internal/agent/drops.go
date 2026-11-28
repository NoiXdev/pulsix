package agent

import (
	"sync"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/noixdev/pulsix/internal/agent/checks"
	"github.com/noixdev/pulsix/internal/pb/agentpb"
)

// dropCounter counts the results the disconnect rings dropped since the
// agent process started (backlog 3.27): check results and probe results
// apart, and the latest loss of check results — those dropped between two
// successful reconnects, with the span of their own timestamps, which is
// the gap they leave in the host's graphs. Every heartbeat carries it
// (sendHeartbeat), so the cause of a gap is readable in Pulsix and not only
// in the monitored host's journal.
//
// It is cumulative and kept in memory only: a heartbeat the manager fails
// to store loses nothing, since the next one carries the same totals, and
// a restart starts again from a later since — as the rings it counts start
// again empty.
//
// since is not the wall clock read at start: an agent can start before its
// host's clock is set (no RTC, a stale saved clock, a resumed VM), and that
// reading would stay wrong for the life of the process. Each report takes
// the clock now minus how long the process has run (monotonic), so it is
// right once the clock is.
type dropCounter struct {
	now     func() time.Time
	elapsed func() time.Duration

	mu     sync.Mutex
	checks uint64
	probes uint64
	// loss is the latest loss of check results (count 0: none yet);
	// lossOpen says whether the next check drop extends it, which holds
	// until a check replay succeeds.
	loss     resultLoss
	lossOpen bool
}

type resultLoss struct {
	count          uint64
	oldest, newest time.Time
}

// newDropCounter counts from now on: now is the clock a report reads,
// elapsed how long the process has run since (a monotonic reading).
func newDropCounter(now func() time.Time, elapsed func() time.Duration) *dropCounter {
	return &dropCounter{now: now, elapsed: elapsed}
}

// checksDropped counts what the check ring evicted.
func (c *dropCounter) checksDropped(e checks.Evicted) {
	n := uint64(e.Aged + e.OverCap)
	if n == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.checks += n
	if !c.lossOpen {
		c.loss, c.lossOpen = resultLoss{count: n, oldest: e.Oldest, newest: e.Newest}, true
		return
	}
	c.loss.count += n
	if e.Oldest.Before(c.loss.oldest) {
		c.loss.oldest = e.Oldest
	}
	if e.Newest.After(c.loss.newest) {
		c.loss.newest = e.Newest
	}
}

// probesDropped counts what the probe ring evicted. Probe results belong
// to other hosts' checks, so they have no loss of their own here.
func (c *dropCounter) probesDropped(e checks.Evicted) {
	n := uint64(e.Aged + e.OverCap)
	if n == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.probes += n
}

// reconnected ends the current loss: the check ring was replayed, so the
// next drop belongs to another outage.
func (c *dropCounter) reconnected() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lossOpen = false
}

// report is the heartbeat's ResultDrops: never nil, zero counts included,
// since "nothing dropped" must not read as "not reported".
func (c *dropCounter) report() *agentpb.ResultDrops {
	since := c.now().Add(-c.elapsed())
	c.mu.Lock()
	defer c.mu.Unlock()
	r := &agentpb.ResultDrops{Since: timestamppb.New(since), CheckResults: c.checks, ProbeResults: c.probes}
	if c.loss.count > 0 {
		r.LastCheckLoss = &agentpb.ResultLoss{Count: c.loss.count,
			Oldest: timestamppb.New(c.loss.oldest), Newest: timestamppb.New(c.loss.newest)}
	}
	return r
}
