package workers_test

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/ca"
	"github.com/noixdev/pulsix/internal/crypto"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/enrolltoken"
	"github.com/noixdev/pulsix/internal/hosts"
	"github.com/noixdev/pulsix/internal/workers"
)

// TestEnrollFollowsTheManagerClock: an enrolment's expiry is written from
// the manager's clock, so the redeem's single-use guard
// (MarkWorkerEnrollmentUsed) judges it on that clock too, never the
// database's now() (backlog 2.165). A manager behind the database redeems
// an enrolment its own clock still calls live; one ahead refuses an
// enrolment its own clock calls expired.
func TestEnrollFollowsTheManagerClock(t *testing.T) {
	var key [32]byte
	copy(key[:], "pulsix-workers-test-key-0123456")
	authority, err := ca.New(&memCAStore{}, crypto.NewBox(key), ca.Config{CommonName: "pulsix-manager", ListenHost: "manager"})
	if err != nil {
		t.Fatal(err)
	}
	if err := authority.Ensure(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		skew  time.Duration
		after time.Duration // the redeem's time after the enrolment's creation
		want  error
	}{
		{"manager behind, live on its clock", -2 * workers.EnrollmentTTL, workers.EnrollmentTTL - time.Minute, nil},
		{"manager ahead, expired on its clock", 2 * workers.EnrollmentTTL, workers.EnrollmentTTL, workers.ErrEnrollmentRefused},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testdb.Open(t)
			q := gen.New(d.Pool())
			org := seedOrg(t, q, "enroll-clock")
			zone := seedZone(t, q, org, "default")
			now := time.Now().Add(tc.skew)
			svc := workers.NewService(workers.NewSQLStore(d), workers.WithSigner(authority),
				workers.WithZones(fakeZones{zones: []hosts.Zone{{ID: zone, OrgID: org, Slug: "default"}}}),
				workers.WithClock(func() time.Time { return now }))
			_, token, err := svc.CreateEnrollment(db.WithOrgScope(ctx, org), org, nil, zone, "fra-1")
			if err != nil {
				t.Fatal(err)
			}
			tok, err := enrolltoken.Parse(token)
			if err != nil {
				t.Fatal(err)
			}
			now = now.Add(tc.after)
			if _, err := svc.Enroll(ctx, workers.EnrollInput{TokenID: tok.ID, Secret: tok.Secret, CSRPEM: newCSR(t)}); !errors.Is(err, tc.want) {
				t.Fatalf("enroll = %v, want %v", err, tc.want)
			}
		})
	}
}

// TestEnrollJudgesExpiryAfterTheLockWait: a redeem that waited for the
// enrolment's row lock is judged at the time it holds the lock, not the
// time it arrived, so a lock wait cannot carry it past the expiry (backlog
// 2.165 fix round 1). The test holds the row lock itself, moves the
// manager's clock to the expiry while the redeem waits, then lets go.
func TestEnrollJudgesExpiryAfterTheLockWait(t *testing.T) {
	var key [32]byte
	copy(key[:], "pulsix-workers-test-key-0123456")
	authority, err := ca.New(&memCAStore{}, crypto.NewBox(key), ca.Config{CommonName: "pulsix-manager", ListenHost: "manager"})
	if err != nil {
		t.Fatal(err)
	}
	if err := authority.Ensure(t.Context()); err != nil {
		t.Fatal(err)
	}
	d := testdb.Open(t)
	q := gen.New(d.Pool())
	org := seedOrg(t, q, "enroll-lockwait")
	zone := seedZone(t, q, org, "default")
	var mu sync.Mutex
	now := time.Now()
	svc := workers.NewService(workers.NewSQLStore(d), workers.WithSigner(authority),
		workers.WithZones(fakeZones{zones: []hosts.Zone{{ID: zone, OrgID: org, Slug: "default"}}}),
		workers.WithClock(func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return now
		}))
	e, token, err := svc.CreateEnrollment(db.WithOrgScope(ctx, org), org, nil, zone, "fra-1")
	if err != nil {
		t.Fatal(err)
	}
	tok, err := enrolltoken.Parse(token)
	if err != nil {
		t.Fatal(err)
	}

	// The login role sees the other sessions' wait events, which the app
	// role cannot, and holds the lock.
	admin, err := pgx.Connect(ctx, testdb.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close(ctx) }()
	holder, err := pgx.Connect(ctx, testdb.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Close(ctx) }()
	tx, err := holder.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM worker_enrollments WHERE id = $1 FOR UPDATE`, e.ID); err != nil {
		t.Fatal(err)
	}
	csr := newCSR(t)
	enrolled := make(chan error, 1)
	go func() {
		_, err := svc.Enroll(ctx, workers.EnrollInput{TokenID: tok.ID, Secret: tok.Secret, CSRPEM: csr})
		enrolled <- err
	}()
	deadline := time.Now().Add(30 * time.Second)
	for {
		var waiting int
		if err := admin.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the redeem never waited for the lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	now = e.ExpiresAt
	mu.Unlock()
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-enrolled; !errors.Is(err, workers.ErrEnrollmentRefused) {
		t.Fatalf("redeem after the lock wait, at the expiry = %v, want ErrEnrollmentRefused", err)
	}
}
