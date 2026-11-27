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

// probeAckWait is how long a probe results message waits for the window
// before the count is taken as drifted and reset. Every manager version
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
type ackWindow struct {
	timer ackTimer
	log   *slog.Logger

	mu      sync.Mutex
	unacked int
	// opened is closed and replaced on every acknowledgement, waking
	// every waiter to look at the count again.
	opened   chan struct{}
	waiters  int
	resynced bool
}

func newAckWindow(timer ackTimer, log *slog.Logger) *ackWindow {
	if timer == nil {
		timer = wallAckTimer
	}
	return &ackWindow{timer: timer, log: log, opened: make(chan struct{})}
}

// sent counts one message that goes out without waiting.
func (w *ackWindow) sent() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.unacked++
}

// acked counts one acknowledgement and wakes the waiters.
func (w *ackWindow) acked() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.unacked > 0 {
		w.unacked--
	}
	close(w.opened)
	w.opened = make(chan struct{})
}

// reserve waits until fewer than probeAckWindow messages are
// unacknowledged and counts the caller's message as sent. It fails when
// ctx (the stream's) ends. A window that stays shut for probeAckWait is
// reset to zero, logged once per stream.
func (w *ackWindow) reserve(ctx context.Context) error {
	var (
		expired <-chan time.Time
		stop    func() bool
	)
	defer func() {
		if stop != nil {
			stop()
		}
	}()
	for {
		w.mu.Lock()
		if w.unacked < probeAckWindow {
			w.unacked++
			w.mu.Unlock()
			return nil
		}
		opened := w.opened
		w.waiters++
		w.mu.Unlock()
		if expired == nil {
			if stop != nil {
				stop()
			}
			expired, stop = w.timer(probeAckWait)
		}
		var err error
		select {
		case <-opened:
		case <-expired:
			w.resync()
			expired = nil
		case <-ctx.Done():
			err = ctx.Err()
		}
		w.mu.Lock()
		w.waiters--
		w.mu.Unlock()
		if err != nil {
			return err
		}
	}
}

// resync resets the count after the window stayed shut for probeAckWait.
func (w *ackWindow) resync() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.resynced && w.log != nil {
		w.log.Warn("probe results waited for the manager's acknowledgements longer than expected; "+
			"counting unacknowledged messages from zero again",
			"waited", probeAckWait, "unacknowledged", w.unacked)
	}
	w.resynced = true
	w.unacked = 0
}

// waiting reports how many probe messages wait for the window (tests).
func (w *ackWindow) waiting() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.waiters
}

// unackedNow reports the count (tests).
func (w *ackWindow) unackedNow() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.unacked
}
