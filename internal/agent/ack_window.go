package agent

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// probeAckWindow is how many messages may be unacknowledged on the stream
// when a probe results message goes out (backlog 3.136). The manager
// acknowledges every message it has processed, a probe batch once it is
// stored, so at most this many probe batches are ever queued at the
// manager or in the transport ahead of a check result: the manager's
// probe lane holds four, and against an older manager, which paces probe
// batches inside its receive loop, a check result waits behind at most two
// instead of everything the stream's flow-control window holds. Two keeps
// one batch on the wire while the previous one is stored.
const probeAckWindow = 2

// probeAckWait is how long a waiting probe results message goes without
// any acknowledgement before the count is taken as drifted and reset. Every manager version
// acknowledges every message it processes, so this is a safety net: a lost
// acknowledgement costs one pause, never a wedged probe runner.
const probeAckWait = 30 * time.Second

// ackTimer starts a timer of d and returns its channel and stop function
// (time.NewTimer by default; tests fire it by hand).
type ackTimer func(d time.Duration) (<-chan time.Time, func() bool)

func wallAckTimer(d time.Duration) (<-chan time.Time, func() bool) {
	t := time.NewTimer(d)
	return t.C, t.Stop
}

// ackWindow counts the messages one stream sent that the manager has not
// acknowledged yet, and holds probe results messages while the count is at
// probeAckWindow. Counting, not matching: acknowledgements carry nothing
// that names their message, and a newer manager acknowledges a probe batch
// after messages sent behind it.
//
// Waiting probe messages are granted the window in the order they began to
// wait (review I1): several rounds of one probe slot can wait at once, and
// the manager keeps the reading stored last, so they must go out in the
// order they were produced. An acknowledgement that frees a place grants it
// to the oldest waiter directly, so a message that never waited cannot
// overtake one that did.
type ackWindow struct {
	timer ackTimer
	log   *slog.Logger

	mu      sync.Mutex
	unacked int
	// queue holds the waiting probe messages, oldest first; a waiter's
	// channel is closed when it is granted.
	queue []chan struct{}
	// acks is closed and replaced on every acknowledgement: it restarts
	// every waiter's probeAckWait (review B2).
	acks     chan struct{}
	resynced bool
	resyncs  int
}

func newAckWindow(timer ackTimer, log *slog.Logger) *ackWindow {
	if timer == nil {
		timer = wallAckTimer
	}
	return &ackWindow{timer: timer, log: log, acks: make(chan struct{})}
}

// sent counts one message that goes out without waiting.
func (w *ackWindow) sent() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.unacked++
}

// acked counts one acknowledgement, grants the freed place to the oldest
// waiter and restarts every waiter's wait.
func (w *ackWindow) acked() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.unacked > 0 {
		w.unacked--
	}
	w.grantLocked()
	close(w.acks)
	w.acks = make(chan struct{})
}

// grantLocked hands free places to the oldest waiters, counting each
// granted message as sent. Called with w.mu held.
func (w *ackWindow) grantLocked() {
	for w.unacked < probeAckWindow && len(w.queue) > 0 {
		w.unacked++
		close(w.queue[0])
		w.queue = w.queue[1:]
	}
}

// reserve waits until the window grants the caller's message a place and
// counts it as sent; with nobody waiting and a free place it returns at
// once. It fails, its place given up, when ctx (the stream's) ends. A
// window that sees no acknowledgement for probeAckWait while a message
// waits is reset to zero (resync), logged once per stream: every manager
// acknowledges every message it processes, so that is a count that
// drifted, never a manager merely pacing.
func (w *ackWindow) reserve(ctx context.Context) error {
	w.mu.Lock()
	if w.unacked < probeAckWindow && len(w.queue) == 0 {
		w.unacked++
		w.mu.Unlock()
		return nil
	}
	granted := make(chan struct{})
	w.queue = append(w.queue, granted)
	acks := w.acks
	w.mu.Unlock()

	expired, stop := w.timer(probeAckWait)
	defer func() { stop() }()
	for {
		select {
		case <-granted:
			return nil
		case <-acks:
			// An acknowledgement arrived: the manager is alive, so the
			// wait for the safety net starts again.
			stop()
			w.mu.Lock()
			acks = w.acks
			w.mu.Unlock()
			expired, stop = w.timer(probeAckWait)
		case <-expired:
			w.resync()
			expired, stop = w.timer(probeAckWait)
		case <-ctx.Done():
			w.leave(granted)
			return ctx.Err()
		}
	}
}

// leave takes a waiter whose stream ended out of the queue; a place it was
// granted meanwhile goes to the next waiter.
func (w *ackWindow) leave(granted chan struct{}) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for i, g := range w.queue {
		if g == granted {
			w.queue = append(w.queue[:i], w.queue[i+1:]...)
			return
		}
	}
	// Already granted: give the place back.
	if w.unacked > 0 {
		w.unacked--
	}
	w.grantLocked()
}

// resync resets the count after probeAckWait without an acknowledgement
// while a message waited, and grants the freed places.
func (w *ackWindow) resync() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.resynced && w.log != nil {
		w.log.Warn("probe results waited for the manager's acknowledgements longer than expected; "+
			"counting unacknowledged messages from zero again",
			"waited", probeAckWait, "unacknowledged", w.unacked)
	}
	w.resynced = true
	w.resyncs++
	w.unacked = 0
	w.grantLocked()
}

// waiting reports how many probe messages wait for the window (tests).
func (w *ackWindow) waiting() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.queue)
}

// unackedNow reports the count (tests).
func (w *ackWindow) unackedNow() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.unacked
}

// resyncCount reports how many times the window resynced (tests).
func (w *ackWindow) resyncCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.resyncs
}
