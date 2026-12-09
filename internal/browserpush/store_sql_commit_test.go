package browserpush

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
)

// TestStoreCommitFailuresAreNamed fails each statement of the store's
// transactions in turn (testdb.QueryFailer.Sweep); the last statement of
// each is its COMMIT, which comes back behind the text naming what it was
// for, with the cause reachable.
func TestStoreCommitFailuresAreNamed(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	ctx := context.Background()
	p256dhText, authText := browserKeys(t)
	p256dh, err := base64.RawURLEncoding.DecodeString(p256dhText)
	if err != nil {
		t.Fatal(err)
	}
	auth, err := base64.RawURLEncoding.DecodeString(authText)
	if err != nil {
		t.Fatal(err)
	}
	reg := func(user uuid.UUID) Registration {
		return Registration{Endpoint: "https://fcm.googleapis.com/fcm/send/" + user.String(), P256dh: p256dh, Auth: auth, Browser: "Firefox", System: "Linux"}
	}
	same := Registration{Endpoint: "https://fcm.googleapis.com/fcm/send/shared", P256dh: p256dh, Auth: auth, Browser: "Firefox", System: "Linux"}

	tests := []struct {
		name, want string
		setup      func(f fixture) func() error
	}{
		{"replace keys", "commit the replacement of the key pair: ", func(f fixture) func() error {
			if _, err := f.d.Pool().Exec(ctx, `DELETE FROM push_installation`); err != nil {
				t.Fatal(err)
			}
			if err := f.store.InsertKeys(ctx, []byte("old"), []byte("sealed")); err != nil {
				t.Fatal(err)
			}
			return func() error {
				_, err := f.store.ReplaceKeys(ctx, []byte("old"), []byte("new"), []byte("sealed"))
				return err
			}
		}},
		{"register a new browser", "commit the browser registration: ", func(f fixture) func() error {
			user, session := f.person(t)
			return func() error { return f.store.Register(ctx, user, session, reg(user), uuid.Must(uuid.NewV7())) }
		}},
		{"register again", "commit the browser registration: ", func(f fixture) func() error {
			user, session := f.person(t)
			if err := f.store.Register(ctx, user, session, reg(user), uuid.Must(uuid.NewV7())); err != nil {
				t.Fatal(err)
			}
			return func() error { return f.store.Register(ctx, user, session, reg(user), uuid.Must(uuid.NewV7())) }
		}},
		{"confirm its own browser", "commit the browser confirmation: ", func(f fixture) func() error {
			user, session := f.person(t)
			if err := f.store.Register(ctx, user, session, reg(user), uuid.Must(uuid.NewV7())); err != nil {
				t.Fatal(err)
			}
			return func() error { _, err := f.store.Confirm(ctx, user, session, reg(user)); return err }
		}},
		{"confirm another person's browser", "commit the browser confirmation: ", func(f fixture) func() error {
			owner, ownerSession := f.person(t)
			other, otherSession := f.person(t)
			e := same
			e.Endpoint += "-" + owner.String()
			if err := f.store.Register(ctx, owner, ownerSession, e, uuid.Must(uuid.NewV7())); err != nil {
				t.Fatal(err)
			}
			return func() error { _, err := f.store.Confirm(ctx, other, otherSession, e); return err }
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var last error
			steps := failer.Sweep(t, func() func() error { return tt.setup(fixtureOn(t, d)) },
				func(step int, err error) { last = err })
			if steps < 2 {
				t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
			}
			if !errors.Is(last, context.Canceled) || !strings.HasPrefix(last.Error(), tt.want) {
				t.Fatalf("the last statement failed with %v, want the commit behind %q", last, tt.want)
			}
		})
	}
}
