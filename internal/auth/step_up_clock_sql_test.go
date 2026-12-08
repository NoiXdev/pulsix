// The step-up window (backlog 2.163) is measured on the manager's clock:
// a session's mfa_at is written from the clock Sessions was built with,
// never from the database's now(), so a database host whose clock is
// minutes off the manager's neither closes the window early nor stretches
// it. These tests skew the manager's clock against the real database.
package auth_test

import (
	"context"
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

func newClockUser(t *testing.T, q *gen.Queries, email string) uuid.UUID {
	t.Helper()
	uid := uuid.Must(uuid.NewV7())
	if _, err := q.CreateUser(context.Background(), gen.CreateUserParams{ID: uid, Email: email, DisplayName: "Clock"}); err != nil {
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
		for i, path := range paths {
			t.Run(skew.String()+"/"+path.name, func(t *testing.T) {
				clock := skewedClock(skew)
				s := auth.NewSessions(q, clock)
				uid := newClockUser(t, q, "step-up-clock-"+skew.String()+"-"+string(rune('a'+i))+"@example.test")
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
