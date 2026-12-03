package personalnotify

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/notifyprefs"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// failingExec is a database whose failAt-th statement fails (0: none);
// every other statement deletes nothing.
type failingExec struct {
	mu     sync.Mutex
	failAt int
	calls  int
}

func (f *failingExec) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.failAt < 0 || f.calls == f.failAt {
		return pgconn.CommandTag{}, errors.New("statement failed")
	}
	return pgconn.NewCommandTag("DELETE 0"), nil
}

func (f *failingExec) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("no queries here")
}

func (f *failingExec) QueryRow(context.Context, string, ...any) pgx.Row { return nil }

func (f *failingExec) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// TestReaperSweepStopsAtTheFailingStep: each step's failure is reported
// with what it was reaping, and the steps after it do not run.
func TestReaperSweepStopsAtTheFailingStep(t *testing.T) {
	steps := []string{"reap notifications", "reap the alert ledger", "reap told persons", "reap announcements",
		"reap the queue", "reap the mail log", "reap the push log", "reap unconfirmed browsers"}
	for i, want := range steps {
		t.Run(want, func(t *testing.T) {
			dbtx := &failingExec{failAt: i + 1}
			err := NewReaper(gen.New(dbtx), nil, time.Hour, time.Now, quiet).Sweep(bg)
			if err == nil || !strings.HasPrefix(err.Error(), want+":") {
				t.Fatalf("Sweep() error = %v, want it to start with %q", err, want)
			}
			if dbtx.count() != i+1 {
				t.Fatalf("statements = %d, want %d (none after the failure)", dbtx.count(), i+1)
			}
		})
	}
	dbtx := &failingExec{}
	if err := NewReaper(gen.New(dbtx), nil, time.Hour, time.Now, quiet).Sweep(bg); err != nil || dbtx.count() != len(steps) {
		t.Fatalf("Sweep() = %v after %d statements, want nil after %d", err, dbtx.count(), len(steps))
	}
}

// TestReaperRunLogsAFailingSweep: the loop logs a failed sweep and keeps
// sweeping.
func TestReaperRunLogsAFailingSweep(t *testing.T) {
	dbtx := &failingExec{failAt: -1}
	var mu sync.Mutex
	var logged bytes.Buffer
	log := slog.New(slog.NewTextHandler(writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return logged.Write(p)
	}), nil))
	ctx, cancel := context.WithCancel(bg)
	done := make(chan struct{})
	go func() {
		NewReaper(gen.New(dbtx), nil, time.Millisecond, time.Now, log).Run(ctx)
		close(done)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for dbtx.count() < 2 {
		if time.Now().After(deadline) {
			t.Fatal("the reaper swept fewer than twice in 10s")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(logged.String(), "personal notification reaper sweep failed") {
		t.Fatalf("log = %q, want the failed sweep", logged.String())
	}
}

type writerFunc func([]byte) (int, error)

func (w writerFunc) Write(p []byte) (int, error) { return w(p) }

// TestMailAndPushStoresSurfaceDatabaseFailures: the queues' reads and
// writes hand a failure back, never an empty claim or a silent outcome.
func TestMailAndPushStoresSurfaceDatabaseFailures(t *testing.T) {
	f := newFixture(t)
	mails, pushes := NewMailSQLStore(f.d), NewPushSQLStore(f.d)
	dead, cancel := context.WithCancel(bg)
	cancel()
	id := uuid.Must(uuid.NewV7())
	m := claimedMail{id: id, org: id, user: id}
	p := claimedPush{id: id, org: id, user: id}

	tests := []struct {
		name string
		want string // the store's own wrap prefix; "" where it returns the driver's error as is
		call func() error
	}{
		{"mail Claim", "claim personal mails: ", func() error { _, err := mails.Claim(dead, time.Minute, 8); return err }},
		{"mail Recipient", "read the mail's recipient: ", func() error { _, err := mails.Recipient(dead, id, id); return err }},
		{"mail Complete", "record a personal mail sent: ", func() error { return mails.Complete(dead, m, "s") }},
		{"mail Retry", "reschedule a personal mail: ", func() error { return mails.Retry(dead, m, time.Minute, "500", "s") }},
		{"mail End", "end a personal mail: ", func() error { return mails.End(dead, m, mailFailed, "500", "s") }},
		{"mail FailStuck", "fail stuck personal mails: ", func() error { _, err := mails.FailStuck(dead); return err }},
		{"push Claim", "claim personal pushes: ", func() error { _, err := pushes.Claim(dead, time.Minute, 8); return err }},
		{"push Recipient", "read the mail's recipient: ", func() error { _, err := pushes.Recipient(dead, id, id); return err }},
		{"push Complete", "record a personal push sent: ", func() error { return pushes.Complete(dead, p, "t") }},
		{"push Retry", "reschedule a personal push: ", func() error { return pushes.Retry(dead, p, time.Minute, "500", "t") }},
		{"push End", "end a personal push: ", func() error { return pushes.End(dead, p, mailFailed, "500", "t") }},
		{"push FailStuck", "fail stuck personal pushes: ", func() error { _, err := pushes.FailStuck(dead); return err }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.call()
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tt.want) {
				t.Fatalf("error = %v, want one wrapping context.Canceled behind %q", err, tt.want)
			}
		})
	}

	if _, err := mails.Recipient(bg, id, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Recipient(no membership) = %v, want ErrNotFound", err)
	}
	org, user := f.org("recipient-extras"), f.user("extras@example.test")
	f.member(org, user, "viewer")
	f.exec(`INSERT INTO org_member_permissions (org_id, user_id, permission) VALUES ($1, $2, 'alerts.read')`, org, user)
	r, err := pushes.Recipient(bg, org, user)
	if err != nil || r.email != "extras@example.test" || len(r.extras) != 1 || r.extras[0] != tenancy.Permission("alerts.read") {
		t.Fatalf("Recipient() = %+v, %v; want the address and the extra permission", r, err)
	}
}

// scriptedPushLog is a PushLogStore with scripted answers.
type scriptedPushLog struct {
	ms      []notifyprefs.Membership
	msErr   error
	rows    []loggedPush
	rowsErr error
	langErr error
}

func (s scriptedPushLog) Memberships(context.Context, uuid.UUID) ([]notifyprefs.Membership, error) {
	return s.ms, s.msErr
}

func (s scriptedPushLog) ListPushes(context.Context, uuid.UUID, []orgEvent, int) ([]loggedPush, error) {
	return s.rows, s.rowsErr
}

func (s scriptedPushLog) MailLanguage(context.Context, uuid.UUID) (string, error) {
	return "en", s.langErr
}

func TestPushLogRecent(t *testing.T) {
	owner := []notifyprefs.Membership{{OrgID: uuid.New(), Name: "Acme", Role: tenancy.RoleOwner}}
	skipped := loggedPush{entry: PushEntry{Status: mailSkipped, Text: "never sent"}}
	sent := loggedPush{entry: PushEntry{Status: "sent", Text: "Disk full on web-1"}}
	pending := loggedPush{entry: PushEntry{Status: "pending", OrgName: "Acme"}, content: mailContent{Event: notifyprefs.EventAlertCritical, Summary: true, Count: 2}}

	t.Run("memberships unreadable", func(t *testing.T) {
		if _, err := NewPushLog(scriptedPushLog{msErr: errors.New("db down")}).Recent(bg, uuid.New()); err == nil || !strings.Contains(err.Error(), "read memberships") {
			t.Fatalf("Recent() error = %v", err)
		}
	})
	t.Run("no memberships", func(t *testing.T) {
		got, err := NewPushLog(scriptedPushLog{}).Recent(bg, uuid.New())
		if err != nil || got == nil || len(got) != 0 {
			t.Fatalf("Recent() = %v, %v; want an empty list", got, err)
		}
	})
	t.Run("log unreadable", func(t *testing.T) {
		if _, err := NewPushLog(scriptedPushLog{ms: owner, rowsErr: errors.New("db down")}).Recent(bg, uuid.New()); err == nil || !strings.Contains(err.Error(), "read the push log") {
			t.Fatalf("Recent() error = %v", err)
		}
	})
	t.Run("language unreadable", func(t *testing.T) {
		if _, err := NewPushLog(scriptedPushLog{ms: owner, rows: []loggedPush{pending}, langErr: errors.New("db down")}).Recent(bg, uuid.New()); err == nil || !strings.Contains(err.Error(), "read the person's language") {
			t.Fatalf("Recent() error = %v", err)
		}
	})
	t.Run("lines", func(t *testing.T) {
		got, err := NewPushLog(scriptedPushLog{ms: owner, rows: []loggedPush{skipped, sent, pending}}).Recent(bg, uuid.New())
		if err != nil || len(got) != 3 {
			t.Fatalf("Recent() = %+v, %v", got, err)
		}
		if got[0].Text != "" || got[1].Text != "Disk full on web-1" || got[2].Text == "" {
			t.Fatalf("texts = %q, %q, %q; want none for the skipped push, the sent text kept, the pending one rendered", got[0].Text, got[1].Text, got[2].Text)
		}
	})
}
