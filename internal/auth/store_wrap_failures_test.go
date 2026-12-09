package auth_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/auth"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// TestFactorAndTokenStoresWrapDatabaseFailures: every account, passkey,
// token and TOTP store call hands a database failure back wrapped with what it did,
// never as a not-found or an empty answer.
func TestFactorAndTokenStoresWrapDatabaseFailures(t *testing.T) {
	d := testdb.Open(t)
	users := auth.NewSQLStore(gen.New(d))
	passkeys := auth.NewSQLPasskeyStore(gen.New(d))
	tokens := auth.NewSQLTokenStore(d)
	totp := auth.NewSQLTOTPStore(d)
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	id, now := uuid.Must(uuid.NewV7()), time.Now()
	for _, c := range []struct {
		name, want string
		call       func() error
	}{
		{"GetUserByEmail", "get user by email: ", func() error { _, err := users.GetUserByEmail(dead, "a@example.test"); return err }},
		{"GetUserByID", "get user: ", func() error { _, err := users.GetUserByID(dead, id); return err }},
		{"SetLocale", "set user locale: ", func() error { return users.SetLocale(dead, id, nil) }},

		{"ListCredentials", "list passkeys: ", func() error { _, err := passkeys.ListCredentials(dead, id); return err }},
		{"AddCredential", "insert passkey: ", func() error {
			return passkeys.AddCredential(dead, id, "key", auth.Credential{ID: id, CredentialID: []byte("c")})
		}},
		{"UpdateCredentialCounter", "update passkey counter: ", func() error { return passkeys.UpdateCredentialCounter(dead, []byte("c"), 1) }},
		{"DeleteCredential", "delete passkey: ", func() error { return passkeys.DeleteCredential(dead, id, id) }},
		{"FindUserByCredentialID", "find passkey: ", func() error { _, err := passkeys.FindUserByCredentialID(dead, []byte("c")); return err }},
		{"PutCeremony", "store ceremony: ", func() error { return passkeys.PutCeremony(dead, id, "login", nil, nil, now) }},
		{"TakeCeremony", "take ceremony: ", func() error { _, _, _, err := passkeys.TakeCeremony(dead, id, time.Now()); return err }},

		{"Insert", "insert token: ", func() error { return tokens.Insert(dead, auth.Token{ID: id, UserID: id, OrgID: id}, []byte("h")) }},
		{"GetByHash", "get token by hash: ", func() error { _, _, err := tokens.GetByHash(dead, []byte("h"), now); return err }},
		{"Usable", "check token usable: ", func() error { _, err := tokens.Usable(dead, id, now); return err }},
		{"ListForOrg", "list tokens: ", func() error { _, err := tokens.ListForOrg(dead, id); return err }},
		{"Get", "get token: ", func() error { _, err := tokens.Get(dead, id, id); return err }},
		{"Update", "update token: ", func() error { _, err := tokens.Update(dead, id, id, "n", nil, nil, now); return err }},
		{"Revoke", "revoke token: ", func() error { return tokens.Revoke(dead, id, id) }},
		{"TouchLastUsed", "touch token: ", func() error { return tokens.TouchLastUsed(dead, id, now) }},
		{"GetPersonalByHash", "get personal token by hash: ", func() error { _, err := tokens.GetPersonalByHash(dead, []byte("h"), now); return err }},
		{"PersonalUsable", "check personal token usable: ", func() error { _, err := tokens.PersonalUsable(dead, id, now); return err }},
		{"TouchPersonalLastUsed", "touch personal token: ", func() error { return tokens.TouchPersonalLastUsed(dead, id) }},

		{"UpsertTOTPSecret", "store TOTP secret: ", func() error { return totp.UpsertTOTPSecret(dead, id, []byte("s"), time.Now()) }},
		{"GetTOTPSecret", "get TOTP secret: ", func() error { _, err := totp.GetTOTPSecret(dead, id); return err }},
		{"SetTOTPLastStep", "set TOTP last step: ", func() error { _, err := totp.SetTOTPLastStep(dead, id, 1); return err }},
		{"ClaimFactorAttempt", "claim factor attempt: ", func() error { _, err := totp.ClaimFactorAttempt(dead, id, now); return err }},
		{"ClearFactorAttempts", "clear factor attempts: ", func() error { return totp.ClearFactorAttempts(dead, id) }},
		{"ReplaceRecoveryCodes", "replace recovery codes: ", func() error { return totp.ReplaceRecoveryCodes(dead, id) }},
		{"DeleteTOTP", "delete TOTP: ", func() error { return totp.DeleteTOTP(dead, id) }},
		{"CountUnusedRecoveryCodes", "count recovery codes: ", func() error { _, err := totp.CountUnusedRecoveryCodes(dead, id); return err }},
		{"UseRecoveryCode", "use recovery code: ", func() error { _, err := totp.UseRecoveryCode(dead, id, []byte("h")); return err }},
		{"ReplaceRecoveryCodesWith", "begin TOTP transaction: ", func() error { return totp.ReplaceRecoveryCodesWith(dead, id, nil) }},
		{"ConfirmEnrol", "begin TOTP transaction: ", func() error { return totp.ConfirmEnrol(dead, id, nil) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := c.call(); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}
}

// TestTOTPStoreTransactionsNameTheFailingStep: a statement that fails
// inside the confirm or the recovery-code swap names the step, and the
// transaction leaves nothing changed.
func TestTOTPStoreTransactionsNameTheFailingStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	uid := seedUser(t, gen.New(d.Pool()), "totp-steps@example.test")
	store := auth.NewSQLTOTPStore(d)
	ctx := context.Background()
	if err := store.UpsertTOTPSecret(ctx, uid, []byte("sealed"), time.Now()); err != nil {
		t.Fatal(err)
	}
	codes := [][]byte{[]byte("a"), []byte("b")}
	for _, c := range []struct {
		name, query, want string
		call              func() error
	}{
		{"confirm", "ConfirmTOTP", "confirm TOTP: ", func() error { return store.ConfirmEnrol(ctx, uid, codes) }},
		{"confirm", "ReplaceRecoveryCodes", "replace recovery codes: ", func() error { return store.ConfirmEnrol(ctx, uid, codes) }},
		{"confirm", "InsertRecoveryCode", "insert recovery code: ", func() error { return store.ConfirmEnrol(ctx, uid, codes) }},
		{"swap", "ReplaceRecoveryCodes", "replace recovery codes: ", func() error { return store.ReplaceRecoveryCodesWith(ctx, uid, codes) }},
		{"swap", "InsertRecoveryCode", "insert recovery code: ", func() error { return store.ReplaceRecoveryCodesWith(ctx, uid, codes) }},
	} {
		t.Run(c.name+"/"+c.query, func(t *testing.T) {
			failer.Fail(c.query, 1)
			defer failer.Reset()
			if err := c.call(); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}
	if n, err := store.CountUnusedRecoveryCodes(ctx, uid); err != nil || n != 0 {
		t.Fatalf("recovery codes after the failed steps = %d, %v; want none", n, err)
	}
	if row, err := store.GetTOTPSecret(ctx, uid); err != nil || row.Confirmed {
		t.Fatalf("secret after the failed steps = %+v, %v; want it unconfirmed", row, err)
	}
}

// TestTOTPStoreCommitFailuresAreNamed fails each statement of the confirm
// and the recovery-code swap in turn (testdb.QueryFailer.Sweep); the last
// statement of each is its COMMIT, which comes back behind the text naming
// what it was for, with the cause reachable, and nothing stays changed.
func TestTOTPStoreCommitFailuresAreNamed(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	store := auth.NewSQLTOTPStore(d)
	ctx := context.Background()
	codes := [][]byte{[]byte("a"), []byte("b")}
	for _, c := range []struct {
		name, want string
		op         func(uid uuid.UUID) error
	}{
		{"confirm", "commit TOTP confirmation: ", func(uid uuid.UUID) error { return store.ConfirmEnrol(ctx, uid, codes) }},
		{"swap", "commit recovery code replacement: ", func(uid uuid.UUID) error { return store.ReplaceRecoveryCodesWith(ctx, uid, codes) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			n := 0
			var last error
			steps := failer.Sweep(t, func() func() error {
				n++
				uid := seedUser(t, gen.New(d.Pool()), fmt.Sprintf("totp-commit-%s-%d@example.test", c.name, n))
				if err := store.UpsertTOTPSecret(ctx, uid, []byte("sealed"), time.Now()); err != nil {
					t.Fatal(err)
				}
				return func() error { return c.op(uid) }
			}, func(step int, err error) { last = err })
			if steps < 4 {
				t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
			}
			if !errors.Is(last, context.Canceled) || !strings.HasPrefix(last.Error(), c.want) {
				t.Fatalf("the last statement failed with %v, want the commit behind %q", last, c.want)
			}
		})
	}
}
