// The step-up window (backlog 2.163) is measured on the manager's clock:
// a session's mfa_at is written from the clock Sessions was built with,
// never from the database's now(), so a database host whose clock is
// minutes off the manager's neither closes the window early nor stretches
// it. These tests skew the manager's clock against the real database.
package auth_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/auth"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// skewedClock is the manager's clock running skew ahead of the database's
// (behind for a negative skew).
func skewedClock(skew time.Duration) func() time.Time {
	return func() time.Time { return time.Now().Add(skew) }
}

func newClockUser(t *testing.T, q *gen.Queries) uuid.UUID {
	t.Helper()
	uid := uuid.Must(uuid.NewV7())
	if _, err := q.CreateUser(context.Background(), gen.CreateUserParams{ID: uid, Email: "clock-" + uid.String() + "@example.test", DisplayName: "Clock"}); err != nil {
		t.Fatal(err)
	}
	return uid
}

// ageProof moves a session's proof an hour into the past on the database's
// clock, so only a fresh stamp can make it fresh again.
func ageProof(t *testing.T, d *db.DB, id uuid.UUID) {
	t.Helper()
	if _, err := d.Pool().Exec(context.Background(), `UPDATE sessions SET mfa_at = now() - interval '1 hour' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
}

func TestStepUpWindowFollowsTheManagerClock(t *testing.T) {
	paths := []struct {
		name string
		// prove opens a session for uid and proves its factor (or password)
		// through the path under test, returning the session's cookie.
		prove func(t *testing.T, s *auth.Sessions, d *db.DB, uid uuid.UUID) string
	}{
		{"created complete", func(t *testing.T, s *auth.Sessions, _ *db.DB, uid uuid.UUID) string {
			_, cookie, err := s.Create(context.Background(), uid, true)
			if err != nil {
				t.Fatal(err)
			}
			return cookie
		}},
		{"created password-only", func(t *testing.T, s *auth.Sessions, _ *db.DB, uid uuid.UUID) string {
			_, cookie, err := s.CreatePasswordOnly(context.Background(), uid)
			if err != nil {
				t.Fatal(err)
			}
			return cookie
		}},
		{"second factor completed", func(t *testing.T, s *auth.Sessions, _ *db.DB, uid uuid.UUID) string {
			id, _, err := s.Create(context.Background(), uid, false)
			if err != nil {
				t.Fatal(err)
			}
			cookie, err := s.MarkMFAComplete(context.Background(), id)
			if err != nil {
				t.Fatal(err)
			}
			return cookie
		}},
		{"factor re-proven", func(t *testing.T, s *auth.Sessions, d *db.DB, uid uuid.UUID) string {
			id, _, err := s.Create(context.Background(), uid, true)
			if err != nil {
				t.Fatal(err)
			}
			ageProof(t, d, id)
			cookie, err := s.MarkMFAComplete(context.Background(), id)
			if err != nil {
				t.Fatal(err)
			}
			return cookie
		}},
		{"enrolment completed", func(t *testing.T, s *auth.Sessions, _ *db.DB, uid uuid.UUID) string {
			id, _, err := s.Create(context.Background(), uid, false)
			if err != nil {
				t.Fatal(err)
			}
			cookie, err := s.MarkEnrolmentComplete(context.Background(), id)
			if err != nil {
				t.Fatal(err)
			}
			return cookie
		}},
		{"password re-proven", func(t *testing.T, s *auth.Sessions, d *db.DB, uid uuid.UUID) string {
			id, _, err := s.CreatePasswordOnly(context.Background(), uid)
			if err != nil {
				t.Fatal(err)
			}
			ageProof(t, d, id)
			cookie, err := s.RefreshPasswordProof(context.Background(), id)
			if err != nil {
				t.Fatal(err)
			}
			return cookie
		}},
	}
	d := testdb.Open(t)
	q := gen.New(d)
	for _, skew := range []time.Duration{10 * time.Minute, -10 * time.Minute} {
		for _, path := range paths {
			t.Run(skew.String()+"/"+path.name, func(t *testing.T) {
				clock := skewedClock(skew)
				s := auth.NewSessions(q, clock)
				uid := newClockUser(t, q)
				before := clock()
				cookie := path.prove(t, s, d, uid)
				after := clock()
				p, err := s.Lookup(context.Background(), cookie)
				if err != nil {
					t.Fatalf("Lookup: %v", err)
				}
				if p.MFAAt == nil {
					t.Fatal("mfa_at is not set")
				}
				// Postgres keeps microseconds: allow for the truncation.
				if p.MFAAt.Before(before.Add(-time.Microsecond)) || p.MFAAt.After(after) {
					t.Fatalf("mfa_at = %v, want the manager's time between %v and %v", *p.MFAAt, before, after)
				}
				if !p.FactorFresh(clock()) {
					t.Fatalf("proof at %v is not fresh at the manager's %v", *p.MFAAt, clock())
				}
				if p.FactorFresh(after.Add(auth.StepUpWindow)) {
					t.Fatalf("proof at %v is still fresh a step-up window later on the manager's clock", *p.MFAAt)
				}
			})
		}
	}
}

// A session's expiry is written from the manager's clock (SessionTTL past
// creation), so it is checked against that clock too: a session the
// manager's clock has expired is refused while the database's now() still
// calls it live, and one it calls live is honoured while the database's
// clock has passed its expiry.
func TestSessionExpiryFollowsTheManagerClock(t *testing.T) {
	type op struct {
		name         string
		passwordOnly bool
		// call runs the operation against session id (cookie) and reports
		// its error.
		call func(s *auth.Sessions, q *gen.Queries, clock *mutableClock, uid, id uuid.UUID, cookie string) error
		// expired is the error the operation answers for an expired session.
		expired error
	}
	ops := []op{
		{"Lookup", false, func(s *auth.Sessions, _ *gen.Queries, _ *mutableClock, _, _ uuid.UUID, cookie string) error {
			_, err := s.Lookup(context.Background(), cookie)
			return err
		}, auth.ErrUnauthenticated},
		{"StillValid", false, func(s *auth.Sessions, _ *gen.Queries, _ *mutableClock, _, id uuid.UUID, _ string) error {
			_, err := s.StillValid(context.Background(), id)
			return err
		}, auth.ErrUnauthenticated},
		{"LockLive", false, func(s *auth.Sessions, _ *gen.Queries, _ *mutableClock, uid, id uuid.UUID, _ string) error {
			return s.LockLive(context.Background(), uid, id)
		}, auth.ErrNotFound},
		{"MarkMFAComplete", false, func(s *auth.Sessions, _ *gen.Queries, _ *mutableClock, _, id uuid.UUID, _ string) error {
			_, err := s.MarkMFAComplete(context.Background(), id)
			return err
		}, auth.ErrNotFound},
		{"RefreshPasswordProof", true, func(s *auth.Sessions, _ *gen.Queries, _ *mutableClock, _, id uuid.UUID, _ string) error {
			_, err := s.RefreshPasswordProof(context.Background(), id)
			return err
		}, auth.ErrPasswordNotTheFactor},
		{"Replace", false, func(s *auth.Sessions, _ *gen.Queries, _ *mutableClock, uid, id uuid.UUID, _ string) error {
			_, err := s.Replace(context.Background(), uid, id, false)
			return err
		}, auth.ErrNotFound},
		{"RevokeReplacedSession", false, func(_ *auth.Sessions, q *gen.Queries, clock *mutableClock, uid, id uuid.UUID, _ string) error {
			n, err := q.RevokeReplacedSession(context.Background(), gen.RevokeReplacedSessionParams{ID: id, UserID: uid, Now: clock.Now()})
			if err == nil && n == 0 {
				err = auth.ErrNotFound
			}
			return err
		}, auth.ErrNotFound},
	}
	d := testdb.Open(t)
	q := gen.New(d)
	for _, managerExpired := range []bool{true, false} {
		for _, o := range ops {
			name := "manager live, database expired/" + o.name
			if managerExpired {
				name = "manager expired, database live/" + o.name
			}
			t.Run(name, func(t *testing.T) {
				// The database's clock is the real one. The manager's either
				// starts there and moves past the session's lifetime, or
				// starts so far behind that the session it opens has already
				// expired on the database's clock.
				clock := newMutableClock(time.Now().Add(-auth.SessionTTL - time.Hour))
				if managerExpired {
					clock = newMutableClock(time.Now())
				}
				s := auth.NewSessions(q, clock.Now)
				uid := newClockUser(t, q)
				create := func(ctx context.Context, uid uuid.UUID) (uuid.UUID, string, error) {
					return s.Create(ctx, uid, true)
				}
				if o.passwordOnly {
					create = s.CreatePasswordOnly
				}
				id, cookie, err := create(context.Background(), uid)
				if err != nil {
					t.Fatal(err)
				}
				if managerExpired {
					clock.Advance(auth.SessionTTL + time.Minute)
				}
				err = o.call(s, q, clock, uid, id, cookie)
				if managerExpired && !errors.Is(err, o.expired) {
					t.Fatalf("%s on a session the manager's clock has expired: %v, want %v", o.name, err, o.expired)
				}
				if !managerExpired && err != nil {
					t.Fatalf("%s on a session the manager's clock calls live: %v", o.name, err)
				}
			})
		}
	}
}

// CreateSession keeps a pending session's proof NULL in the statement
// itself, whatever time the caller passes: only a session created complete
// carries one (backlog 2.163, fix round 1).
func TestCreateSessionStampsOnlyACompleteSession(t *testing.T) {
	d := testdb.Open(t)
	q := gen.New(d)
	ctx := context.Background()
	at := time.Now().Add(-10 * time.Minute).Truncate(time.Microsecond)
	for _, complete := range []bool{false, true} {
		id := uuid.Must(uuid.NewV7())
		if err := q.CreateSession(ctx, gen.CreateSessionParams{
			ID: id, UserID: newClockUser(t, q), SecretHash: []byte("hash"), MfaComplete: complete,
			ExpiresAt: at.Add(auth.SessionTTL), Now: at,
		}); err != nil {
			t.Fatal(err)
		}
		var mfaAt *time.Time
		if err := d.Pool().QueryRow(ctx, `SELECT mfa_at FROM sessions WHERE id = $1`, id).Scan(&mfaAt); err != nil {
			t.Fatal(err)
		}
		switch {
		case !complete && mfaAt != nil:
			t.Fatalf("pending session mfa_at = %v, want NULL", *mfaAt)
		case complete && (mfaAt == nil || !mfaAt.Equal(at)):
			t.Fatalf("complete session mfa_at = %v, want %v", mfaAt, at)
		}
	}
}
