package requestnotify

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alertroutes"
	"github.com/noixdev/pulsix/internal/cronexpr"
	"github.com/noixdev/pulsix/internal/maintenance"
)

// releaseAt is when a message created at now may go out under the delivery
// window w (plan R4): now when there is no window or it is open, else the
// window's next opening, which is the next instant its cron names (the
// window's duration never exceeds the gap between its openings). A window
// that cannot be evaluated counts as open and says so, as an alert route's
// does: a broken window that delivers gets noticed, one that holds does
// not.
func releaseAt(ctx context.Context, log *slog.Logger, w *alertroutes.Window, now time.Time) time.Time {
	return ReleaseAt(ctx, log, w, now)
}

// ReleaseAt is releaseAt for the device notifications (backlog 3.137b),
// which hold their announcements the same way.
func ReleaseAt(ctx context.Context, log *slog.Logger, w *alertroutes.Window, now time.Time) time.Time {
	if w == nil {
		return now
	}
	open, err := maintenance.ActiveAt(w.ToMaintenance(uuid.Nil), now)
	if err == nil && open {
		return now
	}
	var next time.Time
	if err == nil {
		var expr cronexpr.Expr
		var loc *time.Location
		if expr, err = cronexpr.Parse(w.Cron); err == nil {
			if loc, err = time.LoadLocation(w.Timezone); err == nil {
				next = expr.Next(now, loc)
			}
		}
	}
	if err != nil || next.IsZero() {
		log.WarnContext(ctx, "notification: the delivery window cannot be evaluated, delivering at once",
			"cron", w.Cron, "timezone", w.Timezone, "err", err)
		return now
	}
	return next
}
