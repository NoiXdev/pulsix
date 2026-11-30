package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// seedPushUser adds a user with a session and a browser subscribed under
// it, and returns the user and the session (migration 00159, backlog
// 4.44c).
func seedPushUser(t *testing.T, d *db.DB, sessions int) (uuid.UUID, []uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	user := uuid.Must(uuid.NewV7())
	if _, err := d.Pool().Exec(ctx, `INSERT INTO users (id, email, display_name) VALUES ($1, $2, 'p')`, user, user.String()+"@example.test"); err != nil {
		t.Fatal(err)
	}
	var ids []uuid.UUID
	for range sessions {
		s := uuid.Must(uuid.NewV7())
		if _, err := d.Pool().Exec(ctx, `INSERT INTO sessions (id, user_id, secret_hash, expires_at) VALUES ($1, $2, '\x01', now() + interval '1 hour')`, s, user); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Pool().Exec(ctx, `INSERT INTO push_subscriptions (id, user_id, session_id, endpoint, p256dh, auth)
			VALUES ($1, $2, $3, $4, decode(repeat('04', 65), 'hex'), decode(repeat('01', 16), 'hex'))`,
			uuid.Must(uuid.NewV7()), user, s, "https://push.example.test/"+s.String()); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, s)
	}
	return user, ids
}

func pushSessions(t *testing.T, d *db.DB, user uuid.UUID) []string {
	t.Helper()
	rows, err := d.Pool().Query(context.Background(), `SELECT session_id::text FROM push_subscriptions WHERE user_id = $1 ORDER BY 1`, user)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestPushSubscriptionsAreHiddenFromOrgScopes: a person's browsers carry
// no organization, so no organization's scope sees or changes them (plan
// R4).
func TestPushSubscriptionsAreHiddenFromOrgScopes(t *testing.T) {
	ctx := context.Background()
	d := testdb.Open(t)
	org := seedOrg(t, d)
	user, _ := seedPushUser(t, d, 1)
	err := d.WithOrg(ctx, org, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM push_subscriptions`).Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			t.Errorf("an organization's scope sees %d browsers", n)
		}
		tag, err := tx.Exec(ctx, `DELETE FROM push_subscriptions`)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 0 {
			t.Errorf("an organization's scope deleted %d browsers", tag.RowsAffected())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := pushSessions(t, d, user); len(got) != 1 {
		t.Fatalf("browsers after the scoped delete: %v", got)
	}
}

// TestRevokeRemovesTheSessionsBrowsers: the revocation queries remove
// browser subscriptions in the same statement (plan R6): signing out the
// session's, "sign out other sessions" all but the kept one's, ending
// every session all of them.
func TestRevokeRemovesTheSessionsBrowsers(t *testing.T) {
	ctx := context.Background()
	d := testdb.Open(t)
	q := gen.New(d.Pool())

	user, s := seedPushUser(t, d, 3)
	if err := q.RevokeSession(ctx, s[0]); err != nil {
		t.Fatal(err)
	}
	if got := pushSessions(t, d, user); strings.Join(got, ",") != s[1].String()+","+s[2].String() {
		t.Errorf("after signing out the first session: %v", got)
	}
	if err := q.RevokeUserSessionsExcept(ctx, gen.RevokeUserSessionsExceptParams{UserID: user, KeepID: s[2]}); err != nil {
		t.Fatal(err)
	}
	if got := pushSessions(t, d, user); len(got) != 1 || got[0] != s[2].String() {
		t.Errorf("after signing out the other sessions: %v", got)
	}

	other, o := seedPushUser(t, d, 2)
	if err := q.RevokeSessionsForUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	if got := pushSessions(t, d, user); len(got) != 0 {
		t.Errorf("after ending every session: %v", got)
	}
	if got := pushSessions(t, d, other); len(got) != 2 {
		t.Errorf("another person's browsers went too: %v", got)
	}
	// A browser bound to no live session (its session expired) goes too.
	if _, err := d.Pool().Exec(ctx, `UPDATE push_subscriptions SET session_id = NULL WHERE session_id = $1`, o[0]); err != nil {
		t.Fatal(err)
	}
	if err := q.RevokeSessionsForUser(ctx, other); err != nil {
		t.Fatal(err)
	}
	if got := pushSessions(t, d, other); len(got) != 0 {
		t.Errorf("after ending every session of the other person: %v", got)
	}
	if err := q.MovePushSubscriptionsToSession(ctx, gen.MovePushSubscriptionsToSessionParams{OldSession: uuid.New(), NewSession: uuid.New()}); err != nil {
		t.Fatal(err)
	}
}
