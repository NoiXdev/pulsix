package personalnotify

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/noixdev/pulsix/internal/db/gen"
)

// The reaper (plan R15): in-app items older than Retention since their
// last activity, ledger rows past the alert pass's lookback, told rows of
// long-closed alerts, queue rows nobody consumed and finished personal
// mails older than Retention (4.44b R9). Same shape as
// tenancy.InviteReaper: an injected interval, clock and advisory lock.
const (
	// DefaultReaperInterval is one sweep per hour.
	DefaultReaperInterval = time.Hour
	// AdvisoryKeyReaper is this reaper's pg_try_advisory_lock key, the
	// next in the hand-picked series (tenancy.AdvisoryKeyInviteReaper
	// 8318, virt.SweepLockKey 8319). It must never change.
	AdvisoryKeyReaper = int64(8320)
	// ledgerKeep is how long a decided ledger row is kept: past the
	// lookback the anti-join never asks about it again.
	ledgerKeep = 2 * Lookback
	// queueKeep is how long a queued notice may wait.
	queueKeep = 24 * time.Hour
	// BrowserConfirmKeep is how long a browser keeps its push
	// notifications without a page load confirming it (4.44c fix round 1,
	// F7): nobody signs in there any more.
	BrowserConfirmKeep = 30 * 24 * time.Hour
)

// ReaperLocker is the advisory-lock port (schedule.AdvisoryLocker); nil
// skips locking.
type ReaperLocker interface {
	TryLock(ctx context.Context) (bool, error)
	Unlock(ctx context.Context)
}

// Reaper deletes what the personal notifications no longer need.
type Reaper struct {
	q        *gen.Queries
	locker   ReaperLocker
	interval time.Duration
	now      func() time.Time
	log      *slog.Logger
}

// NewReaper wires the reaper; interval <= 0 is DefaultReaperInterval, nil
// now and log take defaults.
func NewReaper(q *gen.Queries, locker ReaperLocker, interval time.Duration, now func() time.Time, log *slog.Logger) *Reaper {
	if interval <= 0 {
		interval = DefaultReaperInterval
	}
	if now == nil {
		now = time.Now
	}
	if log == nil {
		log = slog.Default()
	}
	return &Reaper{q: q, locker: locker, interval: interval, now: now, log: log}
}

// Run sweeps every interval until ctx ends; a failing sweep is logged.
func (r *Reaper) Run(ctx context.Context) {
	t := time.NewTicker(r.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := r.Sweep(ctx); err != nil {
				r.log.ErrorContext(ctx, "personal notification reaper sweep failed", "err", err)
			}
		}
	}
}

// Sweep does one pass under the advisory lock; another manager's pass
// makes it a no-op.
func (r *Reaper) Sweep(ctx context.Context) error {
	if r.locker != nil {
		ok, err := r.locker.TryLock(ctx)
		if err != nil {
			return fmt.Errorf("acquire personal notification reaper lock: %w", err)
		}
		if !ok {
			return nil
		}
		defer r.locker.Unlock(ctx)
	}
	now := r.now()
	if _, err := r.q.ReapPersonalItems(ctx, now.Add(-Retention)); err != nil {
		return fmt.Errorf("reap notifications: %w", err)
	}
	if _, err := r.q.ReapPersonalAlertState(ctx, now.Add(-ledgerKeep)); err != nil {
		return fmt.Errorf("reap the alert ledger: %w", err)
	}
	if _, err := r.q.ReapPersonalAlertTold(ctx, now.Add(-Retention)); err != nil {
		return fmt.Errorf("reap told persons: %w", err)
	}
	if _, err := r.q.ReapPersonalAlertAnnounced(ctx, now.Add(-Retention)); err != nil {
		return fmt.Errorf("reap announcements: %w", err)
	}
	if _, err := r.q.ReapPersonalQueue(ctx, now.Add(-queueKeep)); err != nil {
		return fmt.Errorf("reap the queue: %w", err)
	}
	if _, err := r.q.ReapPersonalMails(ctx, now.Add(-Retention)); err != nil {
		return fmt.Errorf("reap the mail log: %w", err)
	}
	if _, err := r.q.ReapPersonalPushes(ctx, now.Add(-Retention)); err != nil {
		return fmt.Errorf("reap the push log: %w", err)
	}
	if _, err := r.q.ReapUnconfirmedPushSubscriptions(ctx, now.Add(-BrowserConfirmKeep)); err != nil {
		return fmt.Errorf("reap unconfirmed browsers: %w", err)
	}
	return nil
}
