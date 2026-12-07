package hosts_test

import (
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/hosts"
)

// TestValidName: a host name is lower-case letters, digits, dots and
// hyphens, not starting or ending with a dot or hyphen.
func TestValidName(t *testing.T) {
	for name, want := range map[string]bool{
		"web-01": true, "db.internal": true, "a": true,
		"Web": false, "-web": false, "web-": false, ".web": false, "web_01": false, "": false, "web 01": false,
	} {
		if got := hosts.ValidName(name); got != want {
			t.Errorf("ValidName(%q) = %v, want %v", name, got, want)
		}
	}
}

// TestDecodeCursorRefusesWhatItDidNotWrite: a cursor that is not base64,
// has no separator or carries no id is invalid; the empty cursor is the
// first page; a cursor round-trips.
func TestDecodeCursorRefusesWhatItDidNotWrite(t *testing.T) {
	for _, c := range []string{"!!!", base64.RawURLEncoding.EncodeToString([]byte("no-separator")), base64.RawURLEncoding.EncodeToString([]byte("web|not-an-id"))} {
		if _, _, err := hosts.DecodeCursor(c); !errors.Is(err, hosts.ErrInvalidCursor) {
			t.Errorf("DecodeCursor(%q) = %v, want ErrInvalidCursor", c, err)
		}
	}
	if name, id, err := hosts.DecodeCursor(""); err != nil || name != "" || id != uuid.Nil {
		t.Fatalf("empty cursor = %q, %v, %v", name, id, err)
	}
	id := uuid.New()
	if name, got, err := hosts.DecodeCursor(hosts.EncodeCursor("web-01", id)); err != nil || name != "web-01" || got != id {
		t.Fatalf("round trip = %q, %v, %v", name, got, err)
	}
}

// TestActiveRunsAndScopeHosts: no ids count nothing (an empty map, never
// nil); some ids and the scope list are the store's answers.
func TestActiveRunsAndScopeHosts(t *testing.T) {
	store := newHostKeyStore()
	svc := hosts.NewService(store, time.Now)
	org := uuid.Must(uuid.NewV7())
	got, err := svc.ActiveRuns(ctx, org, nil)
	if err != nil || len(got) != 0 || got == nil {
		t.Fatalf("ActiveRuns(none) = %v, %v; want an empty map", got, err)
	}
	if _, err := svc.ActiveRuns(ctx, org, []uuid.UUID{uuid.New()}); err != nil {
		t.Fatal(err)
	}
	if list, err := svc.ListScopeHosts(ctx, org); err != nil || len(list) != 0 {
		t.Fatalf("ListScopeHosts = %v, %v", list, err)
	}
}
