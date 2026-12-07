package browserpush

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// TestTargetsAreThePersonsBrowsersWithTheirKeys: the push test sends to
// exactly the caller's browsers, with the keys each registered.
func TestTargetsAreThePersonsBrowsersWithTheirKeys(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	svc := f.service()
	a, aSession := f.person(t)
	b, bSession := f.person(t)
	p, auth := browserKeys(t)
	for _, reg := range []struct {
		user, session uuid.UUID
		endpoint      string
	}{
		{a, aSession, "https://fcm.googleapis.com/fcm/send/a1"},
		{a, aSession, "https://fcm.googleapis.com/fcm/send/a2"},
		{b, bSession, "https://fcm.googleapis.com/fcm/send/b1"},
	} {
		if err := svc.Register(ctx, reg.user, reg.session, reg.endpoint, p, auth, ""); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.store.Targets(ctx, a)
	if err != nil || len(got) != 2 {
		t.Fatalf("Targets(a) = %+v, %v; want a's two browsers", got, err)
	}
	if got[0].Endpoint != "https://fcm.googleapis.com/fcm/send/a1" || got[1].Endpoint != "https://fcm.googleapis.com/fcm/send/a2" {
		t.Fatalf("Targets(a) endpoints = %q, %q; want registration order", got[0].Endpoint, got[1].Endpoint)
	}
	if len(got[0].P256dh) != 65 || !bytes.Equal(got[0].Auth, []byte("0123456789abcdef")) {
		t.Fatalf("Targets(a)[0] keys = %x / %q, want the registered keys", got[0].P256dh, got[0].Auth)
	}
	if none, err := f.store.Targets(ctx, uuid.Must(uuid.NewV7())); err != nil || len(none) != 0 {
		t.Fatalf("Targets(stranger) = %+v, %v; want none", none, err)
	}
}

// TestLanguageFollowsThePersonThenTheInstallation: a person's own setting
// wins, then the installation's default, then English.
func TestLanguageFollowsThePersonThenTheInstallation(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	u, _ := f.person(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := f.d.Pool().Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	steps := []struct {
		name string
		do   func()
		want string
	}{
		{"nothing set", func() {}, "en"},
		{"installation default", func() {
			exec(`INSERT INTO instance_settings (key, value) VALUES ('default_locale', '"de"')`)
		}, "de"},
		{"the person's own", func() {
			exec(`UPDATE instance_settings SET value = '"de"' WHERE key = 'default_locale'`)
			exec(`UPDATE users SET locale = 'en' WHERE id = $1`, u)
		}, "en"},
	}
	for _, s := range steps {
		s.do()
		if got, err := f.store.Language(ctx, u); err != nil || got != s.want {
			t.Fatalf("%s: Language() = %q, %v; want %q", s.name, got, err, s.want)
		}
	}
}

// TestReplaceKeysLosesToAnotherManager: a replacement of a pair that is no
// longer the stored one changes nothing and keeps the subscriptions.
func TestReplaceKeysLosesToAnotherManager(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	if err := f.store.InsertKeys(ctx, []byte("current"), []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	replaced, err := f.store.ReplaceKeys(ctx, []byte("stale"), []byte("new"), []byte("new-sealed"))
	if err != nil || replaced {
		t.Fatalf("ReplaceKeys(stale) = %v, %v; want false, nil", replaced, err)
	}
	public, _, found, err := f.store.LoadKeys(ctx)
	if err != nil || !found || string(public) != "current" {
		t.Fatalf("LoadKeys() = %q, %v, %v; want the current pair kept", public, found, err)
	}
}

// TestConfirmOfAnUnknownBrowserIsNotOwn: a confirmation for an endpoint
// nobody registered changes nothing.
func TestConfirmOfAnUnknownBrowserIsNotOwn(t *testing.T) {
	f := newFixture(t)
	u, s := f.person(t)
	p, auth := browserKeys(t)
	if own, err := f.service().Confirm(context.Background(), u, s, "https://fcm.googleapis.com/fcm/send/nobody", p, auth); err != nil || own {
		t.Fatalf("Confirm() = %v, %v; want false, nil", own, err)
	}
}

// TestSQLStoreSurfacesDatabaseFailures: a failed read or write is an
// error, never an empty list or a silent "not ours".
func TestSQLStoreSurfacesDatabaseFailures(t *testing.T) {
	f := newFixture(t)
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	id := uuid.Must(uuid.NewV7())
	reg := Registration{Endpoint: "https://fcm.googleapis.com/fcm/send/x"}
	tests := []struct {
		name string
		want string // the store's own wrap prefix
		call func() error
	}{
		{"LoadKeys", "read the key pair: ", func() error { _, _, _, err := f.store.LoadKeys(dead); return err }},
		{"InsertKeys", "insert the key pair: ", func() error { return f.store.InsertKeys(dead, nil, nil) }},
		{"ReplaceKeys", "begin: ", func() error { _, err := f.store.ReplaceKeys(dead, nil, nil, nil); return err }},
		{"List", "list the browsers: ", func() error { _, err := f.store.List(dead, id); return err }},
		{"Targets", "list the browsers: ", func() error { _, err := f.store.Targets(dead, id); return err }},
		{"Register", "begin: ", func() error { return f.store.Register(dead, id, id, reg, id) }},
		{"Confirm", "begin: ", func() error { _, err := f.store.Confirm(dead, id, id, reg); return err }},
		{"Remove", "remove the browser: ", func() error { _, err := f.store.Remove(dead, id, id); return err }},
		{"Language", "read the person's language: ", func() error { _, err := f.store.Language(dead, id); return err }},
		{"Delivered", "record the delivery: ", func() error { return f.store.Delivered(dead, id) }},
		{"Gone", "forget the browser: ", func() error { return f.store.Gone(dead, id) }},
		{"Unreached", "record the push service unreachable: ", func() error { return f.store.Unreached(dead, id) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.call()
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tt.want) {
				t.Fatalf("error = %v, want one wrapping context.Canceled behind %q", err, tt.want)
			}
		})
	}
}
