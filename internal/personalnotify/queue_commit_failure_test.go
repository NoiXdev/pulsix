package personalnotify

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/jobs"
	"github.com/noixdev/pulsix/internal/notifyprefs"
)

// TestQueueCommitFailuresAreNamed fails each statement of the two queue
// writes that end in a commit in turn (testdb.QueryFailer.Sweep): a notice
// queued under a savepoint of the caller's transaction, and a failed run's
// notice in a transaction of its own. The failed release or commit comes
// back behind the text naming it, with the cause reachable.
func TestQueueCommitFailuresAreNamed(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	f := fixture{t, d}
	q := NewQueue(d)
	for _, c := range []struct {
		name, want string
		op         func(org uuid.UUID) error
	}{
		{"savepoint", "release personal notice savepoint: ", func(org uuid.UUID) error {
			tx, err := d.Pool().Begin(bg)
			if err != nil {
				return err
			}
			defer func() { _ = tx.Rollback(bg) }()
			if err := q.EnqueueTx(bg, tx, org, Notice{Event: notifyprefs.EventDeviceWaiting, Subject: Subject{Devices: 1}}); err != nil {
				return err
			}
			return tx.Commit(bg)
		}},
		{"run failed", "release run failed notice savepoint: ", func(org uuid.UUID) error {
			return q.RunGroupFinished(bg, jobs.RunGroupResult{OrgID: org, FirstJobID: uuid.Must(uuid.NewV7()), Status: jobs.StatusFailed})
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			n := 0
			seen := false
			failer.Sweep(t, func() func() error {
				n++
				org := f.org("queue-commit-" + c.name[:3] + strconv.Itoa(n))
				return func() error { return c.op(org) }
			}, func(step int, err error) {
				if errors.Is(err, context.Canceled) && strings.HasPrefix(err.Error(), c.want) {
					seen = true
				}
			})
			if !seen {
				t.Fatalf("no failed step came back behind %q", c.want)
			}
		})
	}
}
