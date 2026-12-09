package personalnotify

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/jobs"
	"github.com/noixdev/pulsix/internal/notifyprefs"
)

// Queue is where the sources other than alerts hand their notices to the
// notifier (plan R10): the run request notifier, the device notifier and
// a finished run group. The notifier takes them in its next pass.
type Queue struct{ d *db.DB }

// NewQueue builds the queue on d.
func NewQueue(d *db.DB) *Queue { return &Queue{d: d} }

func queueable(e notifyprefs.Event) bool {
	switch e {
	case notifyprefs.EventRunRequestWaiting, notifyprefs.EventDeviceWaiting, notifyprefs.EventRunFailed:
		return true
	}
	return false
}

// Enqueue queues n for orgID on its own statement (in ctx's organization
// scope, or the bound transaction).
func (q *Queue) Enqueue(ctx context.Context, orgID uuid.UUID, n Notice) error {
	return enqueue(ctx, gen.New(q.d), orgID, n)
}

// EnqueueTx queues n inside tx under a savepoint, so a failure leaves tx
// usable: the caller logs it and goes on with its own work.
func (q *Queue) EnqueueTx(ctx context.Context, tx pgx.Tx, orgID uuid.UUID, n Notice) error {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin personal notice savepoint: %w", err)
	}
	if err := enqueue(ctx, gen.New(sp), orgID, n); err != nil {
		_ = sp.Rollback(ctx)
		return err
	}
	if err := sp.Commit(ctx); err != nil {
		return fmt.Errorf("release personal notice savepoint: %w", err)
	}
	return nil
}

func enqueue(ctx context.Context, q *gen.Queries, orgID uuid.UUID, n Notice) error {
	if !queueable(n.Event) {
		return fmt.Errorf("personal notice: %s is not queued", n.Event)
	}
	raw, err := json.Marshal(n.Subject)
	if err != nil {
		return fmt.Errorf("encode personal notice: %w", err)
	}
	if err := q.EnqueuePersonalNotice(ctx, gen.EnqueuePersonalNoticeParams{
		OrgID: orgID, Event: string(n.Event), Subject: raw, Link: n.Link, ExcludeUserID: db.NullUUIDUnlessNil(n.ExcludeUser),
	}); err != nil {
		return fmt.Errorf("queue personal notice: %w", err)
	}
	return nil
}

// RunGroupFinished implements jobs.RunGroupSink: a run group that failed
// or errored, whatever started it, queues a run failed notice inside the
// finishing transaction (ctx carries it; d.Begin nests a savepoint, so a
// failure here undoes only this). A dry run notifies nobody, as for the
// channels.
func (q *Queue) RunGroupFinished(ctx context.Context, r jobs.RunGroupResult) error {
	if r.CheckMode || (r.Status != jobs.StatusFailed && r.Status != jobs.StatusError) {
		return nil
	}
	sp, err := q.d.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin personal notice savepoint: %w", err)
	}
	defer func() { _ = sp.Rollback(context.WithoutCancel(ctx)) }()
	if err := gen.New(sp).EnqueuePersonalRunFailed(ctx, gen.EnqueuePersonalRunFailedParams{
		OrgID: r.OrgID, TemplateID: db.NullUUID(r.TemplateID), Link: "runs/" + r.FirstJobID.String(),
	}); err != nil {
		return fmt.Errorf("queue run failed notice: %w", err)
	}
	if err := sp.Commit(ctx); err != nil {
		return fmt.Errorf("release run failed notice savepoint: %w", err)
	}
	return nil
}

var _ jobs.RunGroupSink = (*Queue)(nil)
