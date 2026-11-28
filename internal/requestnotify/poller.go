package requestnotify

import (
	"context"
	"runtime/debug"
	"time"
)

// Run scans every interval (DefaultInterval when zero) until ctx ends. A
// panic in a scan is logged and the next scan runs.
func (n *Notifier) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		n.tickSafely(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (n *Notifier) tickSafely(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			n.log.ErrorContext(ctx, "run request notification scan panicked", "panic", r, "stack", string(debug.Stack()))
		}
	}()
	if err := n.Tick(ctx); err != nil && ctx.Err() == nil {
		n.log.ErrorContext(ctx, "run request notification scan failed", "err", err)
	}
}
