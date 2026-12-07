package auth_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/auth"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// TestSessionsRefuseAndNameTheirFailures: malformed cookies and sessions
// or accounts that do not exist are refused as unauthenticated or not
// found; each statement of renewing a session fails in turn
// (testdb.QueryFailer) behind its wrap text and the old session keeps
// working; a failing lookup is a failure, not a missing session.
func TestSessionsRefuseAndNameTheirFailures(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	q := gen.New(d.Pool())
	ctx := context.Background()
	user := seedUser(t, q, "sessions-paths@example.test")
	sessions := auth.NewSessions(q, time.Now)
	id, cookie, err := sessions.Create(ctx, user, true)
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range []string{"no-dot", "not-a-uuid.secret", id.String() + ".!!not base64!!"} {
		if _, err := sessions.Lookup(ctx, c); !errors.Is(err, auth.ErrUnauthenticated) {
			t.Errorf("Lookup(%q) = %v, want ErrUnauthenticated", c, err)
		}
	}
	unknown := uuid.Must(uuid.NewV7())
	if _, err := sessions.StillValid(ctx, unknown); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Errorf("StillValid(unknown) = %v", err)
	}
	if _, err := sessions.MarkMFAComplete(ctx, unknown); !errors.Is(err, auth.ErrNotFound) {
		t.Errorf("MarkMFAComplete(unknown) = %v", err)
	}
	if err := sessions.LockAccount(ctx, unknown); !errors.Is(err, auth.ErrNotFound) {
		t.Errorf("LockAccount(unknown) = %v", err)
	}
	if err := sessions.LockLive(ctx, user, unknown); !errors.Is(err, auth.ErrNotFound) {
		t.Errorf("LockLive(unknown session) = %v", err)
	}

	for _, c := range []struct {
		name, query, want string
		call              func(*auth.Sessions) error
	}{
		{"replace", "RevokeReplacedSession", "end the replaced session: ", func(s *auth.Sessions) error { _, err := s.Replace(ctx, user, id, false); return err }},
		{"replace", "CreateSession", "open the renewed session: ", func(s *auth.Sessions) error { _, err := s.Replace(ctx, user, id, false); return err }},
		{"replace", "MovePushSubscriptionsToSession", "move the browser push subscriptions: ", func(s *auth.Sessions) error {
			_, err := s.Replace(ctx, user, id, false)
			return err
		}},
		{"replace", "LockUserForEnrolment", "lock the account: ", func(s *auth.Sessions) error { _, err := s.Replace(ctx, user, id, false); return err }},
		{"lock live", "GetSession", "look up session: ", func(s *auth.Sessions) error { return s.LockLive(ctx, user, id) }},
		{"still valid", "GetSession", "look up session: ", func(s *auth.Sessions) error { _, err := s.StillValid(ctx, id); return err }},
		{"mark complete", "MarkSessionMFAComplete", "complete session: ", func(s *auth.Sessions) error { _, err := s.MarkEnrolmentComplete(ctx, id); return err }},
		{"mark MFA complete", "MarkSessionMFAComplete", "complete session: ", func(s *auth.Sessions) error { _, err := s.MarkMFAComplete(ctx, id); return err }},
		{"create", "CreateSession", "create session: ", func(s *auth.Sessions) error { _, _, err := s.Create(ctx, user, true); return err }},
		{"revoke", "RevokeSession", "revoke session: ", func(s *auth.Sessions) error { return s.Revoke(ctx, id) }},
	} {
		t.Run(c.name+"/"+c.query, func(t *testing.T) {
			tx, err := d.Pool().Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx) //nolint:errcheck // every write here is undone
			failer.Fail(c.query, 1)
			defer failer.Reset()
			err = c.call(auth.NewSessions(gen.New(tx), time.Now))
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}

	failer.Fail("GetSession", 1)
	_, err = sessions.Lookup(ctx, cookie)
	failer.Reset()
	if !errors.Is(err, auth.ErrUnauthenticated) {
		t.Fatalf("Lookup with a failing read = %v, want ErrUnauthenticated", err)
	}
	if p, err := sessions.Lookup(ctx, cookie); err != nil || p.UserID != user {
		t.Fatalf("the old session after the failed renewals = %+v, %v; want it still valid", p, err)
	}
}
