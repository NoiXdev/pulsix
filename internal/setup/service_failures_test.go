package setup_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/crypto"
	"github.com/noixdev/pulsix/internal/mail"
	"github.com/noixdev/pulsix/internal/setup"
)

var errSetupStore = errors.New("store down")

// TestCompleteNamesTheFailingStep: each store step of completing setup
// fails in turn; Complete answers behind that step's text and nothing of
// the half-done setup persists, so the wizard can run again.
func TestCompleteNamesTheFailingStep(t *testing.T) {
	in := setup.Input{SetupToken: testToken, AdminEmail: "root@x.test", AdminPassword: "correct horse battery", AdminName: "Root", OrgSlug: "acme", OrgName: "Acme",
		SMTP: &mail.SMTPSettings{Host: "mail.example.test", Port: 587, Username: "u", Password: "p", From: "pulsix@example.test"}}
	for _, c := range []struct {
		method string
		nth    int
		want   string
	}{
		{"AdminExists", 1, "check admin exists: "},
		{"AdminExists", 2, "check admin exists: "},
		{"CreateAdmin", 1, "create instance admin: "},
		{"CreateOrg", 1, "create first organization: "},
		{"SaveSetting", 1, "save smtp settings: "},
	} {
		t.Run(c.method, func(t *testing.T) {
			st := newFakeSetupStore()
			var store setup.Store = st
			if c.nth == 2 {
				// The check inside the transaction: the first, outside it,
				// passes and arms the second.
				store = armingStore{st}
			} else {
				st.failNext[c.method] = errSetupStore
			}
			svc := setup.NewService(store, &fakeSessions{}, crypto.NewBox([32]byte{}), time.Now, testToken)
			_, err := svc.Complete(ctx, in)
			if !errors.Is(err, errSetupStore) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want the store's error behind %q", err, c.want)
			}
			if len(st.users) != 0 || len(st.orgs) != 0 || len(st.settings) != 0 {
				t.Fatalf("a failed setup left users %d, orgs %d, settings %d", len(st.users), len(st.orgs), len(st.settings))
			}
		})
	}
}

// armingStore answers the first AdminExists itself and makes the next one,
// the transaction's, fail.
type armingStore struct{ *fakeSetupStore }

func (a armingStore) AdminExists(c context.Context) (bool, error) {
	ok, err := a.fakeSetupStore.AdminExists(c)
	a.failNext["AdminExists"] = errSetupStore
	return ok, err
}

// TestStatusAndSettingsReadsNameTheFailingStep: the wizard's status and
// the stored mail settings fail named when the store or the stored value
// does.
func TestStatusAndSettingsReadsNameTheFailingStep(t *testing.T) {
	st := newFakeSetupStore()
	svc := setup.NewService(st, &fakeSessions{}, crypto.NewBox([32]byte{}), time.Now, testToken)

	st.failNext["AdminExists"] = errSetupStore
	if _, err := svc.Status(ctx); !errors.Is(err, errSetupStore) || !strings.HasPrefix(err.Error(), "check admin exists: ") {
		t.Fatalf("status = %v", err)
	}
	st.failNext["LoadSetting"] = errSetupStore
	if _, err := svc.Status(ctx); !errors.Is(err, errSetupStore) || !strings.HasPrefix(err.Error(), "load default locale: ") {
		t.Fatalf("status locale = %v", err)
	}
	if _, err := svc.Complete(ctx, setup.Input{SetupToken: testToken, AdminEmail: "root@x.test", AdminPassword: "correct horse battery", AdminName: "Root", OrgSlug: "acme", OrgName: "Acme"}); err != nil {
		t.Fatal(err)
	}
	st.failNext["AdminMFAEnrolled"] = errSetupStore
	if _, err := svc.Status(ctx); !errors.Is(err, errSetupStore) || !strings.HasPrefix(err.Error(), "check admin mfa enrolment: ") {
		t.Fatalf("status mfa = %v", err)
	}

	// Only a password that does not open is mail.ErrPasswordDoesNotOpen
	// (backlog 2.159): the settings API names that cause, and answers a
	// store failure or a damaged blob with the generic 500.
	st.failNext["LoadSetting"] = errSetupStore
	if _, err := svc.LoadSMTP(ctx); !errors.Is(err, errSetupStore) || errors.Is(err, mail.ErrPasswordDoesNotOpen) {
		t.Fatalf("smtp read = %v", err)
	}
	st.settings["smtp"] = []byte("not json")
	if _, err := svc.LoadSMTP(ctx); err == nil || !strings.HasPrefix(err.Error(), "unmarshal smtp settings: ") || errors.Is(err, mail.ErrPasswordDoesNotOpen) {
		t.Fatalf("smtp not json = %v", err)
	}
	st.settings["smtp"] = []byte(`{"host":"h","password_sealed":"AAAA"}`)
	if _, err := svc.LoadSMTP(ctx); err == nil || !strings.HasPrefix(err.Error(), "open smtp password: ") || !errors.Is(err, mail.ErrPasswordDoesNotOpen) {
		t.Fatalf("smtp sealed password that does not open = %v, want mail.ErrPasswordDoesNotOpen", err)
	}
}

// TestStoredSMTP (backlog 2.161): the settings page's read returns every
// field but the password, and reports a password that does not open with
// the master key (a restore under another key) as a flag, not an error, so
// the admin still sees what is stored. Not configured, a store failure and
// a damaged blob stay errors.
func TestStoredSMTP(t *testing.T) {
	st := newFakeSetupStore()
	svc := setup.NewService(st, &fakeSessions{}, crypto.NewBox([32]byte{}), time.Now, testToken)

	if _, err := svc.StoredSMTP(ctx); !errors.Is(err, setup.ErrNotFound) || !errors.Is(err, mail.ErrNotConfigured) {
		t.Fatalf("not configured = %v, want ErrNotFound and mail.ErrNotConfigured", err)
	}

	want := mail.SMTPSettings{Host: "mail.example.test", Port: 2525, Username: "u", From: "pulsix@example.test", StartTLS: true}
	saved := want
	saved.Password = "s3cret"
	if err := svc.SaveSMTP(ctx, saved); err != nil {
		t.Fatal(err)
	}
	got, err := svc.StoredSMTP(ctx)
	if err != nil || got.Settings != want || got.PasswordDoesNotOpen {
		t.Fatalf("stored = %+v, %v; want %+v without the password, and a password that opens", got, err, want)
	}

	st.settings["smtp"] = []byte(`{"host":"h","port":25,"username":"u","from":"f@example.test","start_tls":true,"password_sealed":"AAAA"}`)
	got, err = svc.StoredSMTP(ctx)
	wantStale := mail.SMTPSettings{Host: "h", Port: 25, Username: "u", From: "f@example.test", StartTLS: true}
	if err != nil || got.Settings != wantStale || !got.PasswordDoesNotOpen {
		t.Fatalf("stale password = %+v, %v; want %+v and PasswordDoesNotOpen", got, err, wantStale)
	}

	st.failNext["LoadSetting"] = errSetupStore
	if _, err := svc.StoredSMTP(ctx); !errors.Is(err, errSetupStore) {
		t.Fatalf("store failure = %v", err)
	}
	st.settings["smtp"] = []byte("not json")
	if _, err := svc.StoredSMTP(ctx); err == nil || !strings.HasPrefix(err.Error(), "unmarshal smtp settings: ") {
		t.Fatalf("damaged blob = %v", err)
	}
}
