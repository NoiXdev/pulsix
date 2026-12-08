package accounts_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/accounts"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/paging"
)

// TestSQLStoreSurfacesDatabaseFailures: every store call hands a database
// failure back behind its own wrap text instead of a not-found or an empty
// answer. The count after a page that was read fails on its own
// (testdb.QueryFailer).
func TestSQLStoreSurfacesDatabaseFailures(t *testing.T) {
	failer := &testdb.QueryFailer{}
	store := accounts.NewSQLStore(testdb.OpenTraced(t, failer))
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	id := uuid.Must(uuid.NewV7())
	now := time.Now()
	page := func(sort string, desc bool) paging.Page {
		return paging.Page{Number: 1, Size: 25, Sort: sort, Desc: desc}
	}
	for _, c := range []struct {
		name, want string
		call       func() error
	}{
		{"LockPassword", "lock user password: ", func() error { _, err := store.LockPassword(dead, id); return err }},
		{"ReadPassword", "get user password: ", func() error { _, err := store.ReadPassword(dead, id); return err }},
		{"SetPassword", "set user password: ", func() error { return store.SetPassword(dead, id, "h", true) }},
		{"RevokeSessionsExcept", "revoke user sessions: ", func() error { return store.RevokeSessionsExcept(dead, id, id) }},
		{"ListAccounts", "list accounts: ", func() error { _, err := store.ListAccounts(dead, "", "", 10); return err }},
		{"ListAccountsPage by email", "list accounts page: ", func() error {
			_, _, err := store.ListAccountsPage(dead, "", page(accounts.SortEmail, false))
			return err
		}},
		{"ListAccountsPage sorted", "list accounts page: ", func() error {
			_, _, err := store.ListAccountsPage(dead, "", page(accounts.SortName, true))
			return err
		}},
		{"GetAccount", "get account: ", func() error { _, err := store.GetAccount(dead, id, time.Now()); return err }},
		{"ListMemberships", "list memberships: ", func() error { _, err := store.ListMemberships(dead, id, id); return err }},
		{"LockAccount", "lock account: ", func() error { _, err := store.LockAccount(dead, id); return err }},
		{"HasSecondFactor", "read second factors: ", func() error { _, err := store.HasSecondFactor(dead, id); return err }},
		{"SetTemporaryPassword", "set temporary password: ", func() error { return store.SetTemporaryPassword(dead, id, "h", now) }},
		{"RevokeAllSessions", "revoke sessions: ", func() error { return store.RevokeAllSessions(dead, id) }},
		{"DeleteSecondFactors", "delete second factors: ", func() error { return store.DeleteSecondFactors(dead, id) }},
		{"ClearLockPIN", "clear lock PIN: ", func() error { return store.ClearLockPIN(dead, id) }},
		{"Reactivate", "reactivate user: ", func() error { return store.Reactivate(dead, id) }},
		{"NoticeRecipient", "get notice recipient: ", func() error { _, err := store.NoticeRecipient(dead, id); return err }},
		{"AccountByEmail", "get account by email: ", func() error { _, err := store.AccountByEmail(dead, "a@example.test"); return err }},
		{"CountResetTokensSince", "count reset tokens: ", func() error { _, err := store.CountResetTokensSince(dead, id, now); return err }},
		{"VoidResetTokens", "void reset tokens: ", func() error { return store.VoidResetTokens(dead, id, now) }},
		{"InsertResetToken", "insert reset token: ", func() error {
			return store.InsertResetToken(dead, accounts.ResetToken{ID: id, UserID: id, Hash: []byte{1}, CreatedAt: now, ExpiresAt: now})
		}},
		{"ResetTokenOwner", "reset token owner: ", func() error { _, err := store.ResetTokenOwner(dead, []byte{1}); return err }},
		{"LockResetToken", "lock reset token: ", func() error { return store.LockResetToken(dead, []byte{1}, id, now) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := c.call(); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}

	t.Run("CountAccounts after the page", func(t *testing.T) {
		failer.Fail("CountAccounts", 1)
		defer failer.Reset()
		_, _, err := store.ListAccountsPage(context.Background(), "", page(accounts.SortEmail, false))
		if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "count accounts: ") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("unknown sort key", func(t *testing.T) {
		if _, _, err := store.ListAccountsPage(context.Background(), "", page("shoe size", false)); !errors.Is(err, accounts.ErrInvalidInput) {
			t.Fatalf("err = %v, want ErrInvalidInput", err)
		}
	})
}
