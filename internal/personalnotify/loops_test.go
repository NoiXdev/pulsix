package personalnotify

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/notifyprefs"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// TestNotifierRunTicksUntilCancelled: the loop announces on its own and
// stops with its context.
func TestNotifierRunTicksUntilCancelled(t *testing.T) {
	w := newWorld(t, "loop")
	a := w.alert("crit")
	w.event(a, "opened")
	n := NewNotifier(w.d, alerts.NewSQLStore(w.d), w.groups, nil, nil, quiet)
	ctx, cancel := context.WithCancel(bg)
	done := make(chan struct{})
	go func() {
		n.Run(ctx, 10*time.Millisecond)
		close(done)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for w.items(w.viewer, notifyprefs.EventAlertCritical) == 0 {
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("the loop never announced")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
}

// TestTickSurvivesAPanic: a panicking tick is logged, not fatal.
func TestTickSurvivesAPanic(t *testing.T) {
	NewNotifier(nil, nil, nil, nil, nil, quiet).tickSafely(bg)
}

type lockerFake struct {
	ok       bool
	err      error
	unlocked bool
}

func (l *lockerFake) TryLock(context.Context) (bool, error) { return l.ok, l.err }
func (l *lockerFake) Unlock(context.Context)                { l.unlocked = true }

// TestReaperHonoursItsLock: another manager's lock makes the sweep a
// no-op, an error is reported, a held lock is released.
func TestReaperHonoursItsLock(t *testing.T) {
	f := newFixture(t)
	org := f.org("lock")
	f.exec(`INSERT INTO personal_notify_queue (org_id, event, created_at) VALUES ($1, 'run_failed', now() - interval '2 days')`, org)
	busy := &lockerFake{}
	if err := NewReaper(gen.New(f.d), busy, 0, nil, quiet).Sweep(bg); err != nil || f.count(`SELECT count(*) FROM personal_notify_queue`) != 1 {
		t.Fatalf("swept under another manager's lock: %v", err)
	}
	boom := &lockerFake{err: errors.New("lock pool down")}
	if err := NewReaper(gen.New(f.d), boom, 0, nil, quiet).Sweep(bg); err == nil {
		t.Fatal("a lock error went unreported")
	}
	mine := &lockerFake{ok: true}
	if err := NewReaper(gen.New(f.d), mine, 0, nil, quiet).Sweep(bg); err != nil || !mine.unlocked || f.count(`SELECT count(*) FROM personal_notify_queue`) != 0 {
		t.Fatalf("sweep with the lock: %v, unlocked %v", err, mine.unlocked)
	}
	ctx, cancel := context.WithCancel(bg)
	cancel()
	NewReaper(gen.New(f.d), mine, time.Millisecond, nil, quiet).Run(ctx)
}

// TestEnqueueTxKeepsTheTransactionUsable: a refused notice leaves the
// caller's transaction working; an accepted one commits with it.
func TestEnqueueTxKeepsTheTransactionUsable(t *testing.T) {
	f := newFixture(t)
	org := f.org("tx")
	q := NewQueue(f.d)
	tx, err := f.d.Pool().Begin(bg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(bg) }()
	if err := q.EnqueueTx(bg, tx, org, Notice{Event: notifyprefs.EventAlertCritical}); err == nil {
		t.Fatal("an alert notice was queued")
	}
	if err := q.EnqueueTx(bg, tx, org, Notice{Event: notifyprefs.EventDeviceWaiting, Subject: Subject{Devices: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(bg); err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT count(*) FROM personal_notify_queue WHERE org_id = $1`, org); n != 1 {
		t.Fatalf("queued = %d", n)
	}
}

// TestInboxRefusesAForeignOrganization: list and mark-all name the
// organization by slug; one the person does not belong to is not found.
func TestInboxRefusesAForeignOrganization(t *testing.T) {
	f := newFixture(t)
	f.org("theirs")
	alice := f.user("foreign@example.test")
	inbox := NewInbox(NewSQLStore(f.d), nil)
	if _, err := inbox.List(bg, alice, "theirs", 500); !errors.Is(err, ErrNotFound) {
		t.Fatalf("list: %v", err)
	}
	if err := inbox.MarkAllRead(bg, alice, "theirs"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("mark all: %v", err)
	}
}
