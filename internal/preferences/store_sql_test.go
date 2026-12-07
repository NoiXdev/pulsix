package preferences_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/preferences"
)

func TestStoreUpsertRoundTrip(t *testing.T) {
	d := testdb.Open(t)
	q := gen.New(d.Pool())
	uid := uuid.Must(uuid.NewV7())
	if _, err := q.CreateUser(t.Context(), gen.CreateUserParams{ID: uid, Email: "prefs@example.test", DisplayName: "U"}); err != nil {
		t.Fatal(err)
	}
	st := preferences.NewSQLStore(q)

	if _, err := st.Get(t.Context(), uid); !errors.Is(err, preferences.ErrNotFound) {
		t.Fatalf("Get without a row: %v, want ErrNotFound", err)
	}
	first := preferences.Prefs{Density: "compact", PageSize: 50, Lists: map[string]preferences.List{"hosts": {Columns: []string{"name"}}}}
	if _, err := st.Put(t.Context(), uid, first); err != nil {
		t.Fatal(err)
	}
	second := preferences.Prefs{Density: "comfortable", PageSize: 10, Lists: map[string]preferences.List{"agents": {Columns: []string{"name", "agent.version"}}}}
	put, err := st.Put(t.Context(), uid, second)
	if err != nil {
		t.Fatal(err)
	}
	got, err := st.Get(t.Context(), uid)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []preferences.Prefs{put, got} {
		if p.Density != "comfortable" || p.PageSize != 10 || len(p.Lists) != 1 ||
			len(p.Lists["agents"].Columns) != 2 || p.Lists["agents"].Columns[1] != "agent.version" {
			t.Fatalf("stored = %+v, want the second document only", p)
		}
	}

	if _, err := d.Pool().Exec(t.Context(), `DELETE FROM users WHERE id = $1`, uid); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Get(t.Context(), uid); !errors.Is(err, preferences.ErrNotFound) {
		t.Fatalf("Get after deleting the user: %v, want ErrNotFound", err)
	}
}

// TestStoreFailures: a database failure comes back wrapped with what the
// store did, never as "no preferences", and a stored lists document that is not an object is
// a decode error rather than empty lists.
func TestStoreFailures(t *testing.T) {
	d := testdb.Open(t)
	q := gen.New(d.Pool())
	uid := uuid.Must(uuid.NewV7())
	if _, err := q.CreateUser(t.Context(), gen.CreateUserParams{ID: uid, Email: "prefs-fail@example.test", DisplayName: "U"}); err != nil {
		t.Fatal(err)
	}
	st := preferences.NewSQLStore(q)

	dead, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := st.Get(dead, uid); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "get preferences: ") {
		t.Fatalf("Get on an ended context = %v", err)
	}
	if _, err := st.Put(dead, uid, preferences.Prefs{Density: "compact", PageSize: 10}); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "save preferences: ") {
		t.Fatalf("Put on an ended context = %v", err)
	}

	if _, err := st.Put(t.Context(), uid, preferences.Prefs{Density: "compact", PageSize: 10}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool().Exec(t.Context(), `UPDATE user_preferences SET lists = '[1, 2]' WHERE user_id = $1`, uid); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Get(t.Context(), uid); err == nil || !strings.HasPrefix(err.Error(), "decode lists: ") {
		t.Fatalf("Get of a list array = %v; want a decode error", err)
	}
}
