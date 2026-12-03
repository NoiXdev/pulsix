package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// failNth runs statements on a real database but fails the failAt-th one
// (1-based) with err, so a test reaches a step behind statements that
// succeeded.
type failNth struct {
	inner         gen.DBTX
	failAt, calls int
	err           error
}

func (f *failNth) fail() bool { f.calls++; return f.calls == f.failAt }

func (f *failNth) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if f.fail() {
		return pgconn.CommandTag{}, f.err
	}
	return f.inner.Exec(ctx, sql, args...)
}

func (f *failNth) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if f.fail() {
		return nil, f.err
	}
	return f.inner.Query(ctx, sql, args...)
}

func (f *failNth) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if f.fail() {
		return errRow{f.err}
	}
	return f.inner.QueryRow(ctx, sql, args...)
}

type errRow struct{ err error }

func (r errRow) Scan(...any) error { return r.err }

// TestPasswordOnlyStoreStepsNameTheirFailure: every statement of the
// password-only session store reports which step failed, and a session
// of another account, or a locked one, is refused for what it is.
func TestPasswordOnlyStoreStepsNameTheirFailure(t *testing.T) {
	d := testdb.Open(t)
	ctx := context.Background()
	q := gen.New(d.Pool())
	seed := func(email string) uuid.UUID {
		uid := uuid.Must(uuid.NewV7())
		if _, err := q.CreateUser(ctx, gen.CreateUserParams{ID: uid, Email: email, DisplayName: email}); err != nil {
			t.Fatal(err)
		}
		return uid
	}
	owner, other := seed("owner@example.test"), seed("other@example.test")
	sid, _, err := NewSessions(q, time.Now).CreatePasswordOnly(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	boom := errors.New("connection reset")
	failing := func(n int) *Sessions {
		return NewSessions(gen.New(&failNth{inner: d.Pool(), failAt: n, err: boom}), time.Now)
	}

	tests := []struct {
		name    string
		call    func() error
		wantMsg string // "" where the store hands the driver's error back as is (backlog 7.128)
	}{
		{"refresh the proof", func() error { _, err := failing(1).RefreshPasswordProof(ctx, sid); return err }, ""},
		{"enrolment: peek at the session", func() error { _, err := failing(1).lockLiveForEnrolment(ctx, owner, sid); return err }, "look up session: "},
		{"enrolment: check the factor", func() error { _, err := failing(2).lockLiveForEnrolment(ctx, owner, sid); return err }, "check second factor: "},
		{"enrolment: lock the account", func() error { _, err := failing(3).lockLiveForEnrolment(ctx, owner, sid); return err }, "lock the account for a factor removal: "},
		{"enrolment: read the session under the lock", func() error { _, err := failing(4).lockLiveForEnrolment(ctx, owner, sid); return err }, "look up session: "},
		{"take the sign-in mark", func() error { _, err := failing(1).TakePasswordOnlySignin(ctx, owner); return err }, "take the password-only sign-in mark: "},
		{"require complete", func() error { return failing(1).RequireComplete(ctx, owner, sid) }, "look up session: "},
		{"revoke organization tokens", func() error { return failing(1).RevokeAccountTokens(ctx, owner) }, "revoke organization tokens: "},
		{"revoke personal tokens", func() error { return failing(2).RevokeAccountTokens(ctx, owner) }, "revoke personal tokens: "},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call()
			if !errors.Is(err, boom) || !strings.HasPrefix(err.Error(), tc.wantMsg) {
				t.Fatalf("err = %v; want %q… wrapping the driver's error", err, tc.wantMsg)
			}
		})
	}

	s := NewSessions(q, time.Now)
	if _, err := s.lockLiveForEnrolment(ctx, other, sid); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another account's session for enrolment = %v; want ErrNotFound", err)
	}
	if err := s.RequireComplete(ctx, other, sid); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("another account's session = %v; want ErrUnauthenticated", err)
	}
	if _, err := d.Pool().Exec(ctx, `UPDATE sessions SET locked_at = now() WHERE id = $1`, sid); err != nil {
		t.Fatal(err)
	}
	if err := s.RequireComplete(ctx, owner, sid); !errors.Is(err, ErrSessionLocked) {
		t.Fatalf("a locked session = %v; want ErrSessionLocked", err)
	}
}
