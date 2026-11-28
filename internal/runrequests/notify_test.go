package runrequests_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/runrequests"
)

// recordingNotifier records the decisions the service reports (backlog
// 2.117).
type recordingNotifier struct{ decided []uuid.UUID }

func (n *recordingNotifier) Decided(_ context.Context, _, id uuid.UUID) {
	n.decided = append(n.decided, id)
}

func TestDecisionsAreReportedOnlyWhenTheyStand(t *testing.T) {
	w := newWiring()
	n := &recordingNotifier{}
	w.svc.SetNotifier(n)

	rejected := w.create(t)
	if _, err := w.svc.Reject(context.Background(), w.org, rejected.ID, uuid.Must(uuid.NewV7())); err != nil {
		t.Fatal(err)
	}
	approved := w.create(t)
	_, _, fp, _ := w.svc.Get(context.Background(), w.org, approved.ID)
	if _, err := w.svc.Approve(context.Background(), w.org, approved.ID, uuid.Must(uuid.NewV7()), fp, nil, false); err != nil {
		t.Fatal(err)
	}
	if len(n.decided) != 2 || n.decided[0] != rejected.ID || n.decided[1] != approved.ID {
		t.Fatalf("reported %v, want the rejection then the approval", n.decided)
	}

	// An approval whose enqueue fails goes back to pending: not reported.
	failing := w.create(t)
	_, _, fp, _ = w.svc.Get(context.Background(), w.org, failing.ID)
	w.enq.err = errors.New("queue down")
	if _, err := w.svc.Approve(context.Background(), w.org, failing.ID, uuid.Must(uuid.NewV7()), fp, nil, false); err == nil {
		t.Fatal("approval with a failing enqueue succeeded")
	}
	// A refused decision (already decided) is not reported either.
	if _, err := w.svc.Reject(context.Background(), w.org, rejected.ID, uuid.Must(uuid.NewV7())); !errors.Is(err, runrequests.ErrDecided) {
		t.Fatalf("second reject = %v", err)
	}
	if len(n.decided) != 2 {
		t.Fatalf("reported %v after a failed approval and a refused rejection", n.decided)
	}
}

func TestLookupReadsTheEffectiveStatusAndToken(t *testing.T) {
	w := newWiring()
	r := w.create(t)
	w.store.tokens[*r.RequestedByToken] = runrequests.TokenRecord{Name: "claude-laptop"}
	got, err := w.svc.Lookup(context.Background(), w.org, r.ID)
	if err != nil || got.Status != runrequests.StatusPending || got.TokenName != "claude-laptop" {
		t.Fatalf("lookup = %+v %v", got, err)
	}
	if w.pics.calls != 0 {
		t.Fatalf("lookup resolved %d pictures, want none", w.pics.calls)
	}
	w.now = w.now.Add(2 * time.Hour)
	if got, _ := w.svc.Lookup(context.Background(), w.org, r.ID); got.Status != runrequests.StatusExpired {
		t.Fatalf("after the expiry = %s", got.Status)
	}
	if _, err := w.svc.Lookup(context.Background(), w.org, uuid.Must(uuid.NewV7())); !errors.Is(err, runrequests.ErrNotFound) {
		t.Fatalf("unknown = %v", err)
	}
}
