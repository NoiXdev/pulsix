package audit_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/audit"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/paging"
)

// TestSQLStoreSurfacesFailures: every feed read and the insert hand a
// database failure back behind their wrap text, a malformed cursor is
// refused before any read, the
// count after a read page fails on its own, and a stored event whose meta
// no longer decodes fails the listing instead of reading as empty.
func TestSQLStoreSurfacesFailures(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	ctx := context.Background()
	q := gen.New(d.Pool())
	store := audit.NewSQLStore(d)
	org := seedOrg(t, q, "audit-failures")
	actor := seedUser(t, q, "audit-failures@example.test")
	dead, cancel := context.WithCancel(ctx)
	cancel()
	desc := paging.Page{Number: 1, Size: 10, Sort: audit.SortAt, Desc: true}
	asc := paging.Page{Number: 1, Size: 10, Sort: audit.SortAt}

	for _, c := range []struct {
		name, want string
		call       func() error
	}{
		{"Insert", "insert audit event: ", func() error {
			return store.Insert(dead, audit.Event{ID: uuid.Must(uuid.NewV7()), OrgID: &org, ActorKind: audit.ActorKindSystem, Action: "x", At: time.Now()})
		}},
		{"List", "list audit events: ", func() error { _, _, err := store.List(dead, org, audit.Filter{}, "", 10); return err }},
		{"ListForActor", "list audit events for actor: ", func() error { _, _, err := store.ListForActor(dead, actor, audit.Filter{}, "", 10); return err }},
		{"ListPage newest", "list audit events page: ", func() error { _, _, err := store.ListPage(dead, org, audit.Filter{}, desc); return err }},
		{"ListPage oldest", "list audit events page: ", func() error { _, _, err := store.ListPage(dead, org, audit.Filter{}, asc); return err }},
		{"ListForActorPage", "list audit events page: ", func() error {
			_, _, err := store.ListForActorPage(dead, actor, audit.Filter{}, desc)
			return err
		}},
		{"LastActor", "find who stopped job j1: ", func() error {
			_, err := store.LastActor(dead, org, "job", "j1", time.Now().Add(-time.Hour), audit.StopActions{Stop: []string{"cancelJob"}})
			return err
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := c.call(); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}

	t.Run("malformed cursor", func(t *testing.T) {
		if _, _, err := store.List(ctx, org, audit.Filter{}, "not-a-cursor", 10); err == nil {
			t.Fatal("List accepted a malformed cursor")
		}
		if _, _, err := store.ListForActor(ctx, actor, audit.Filter{}, "not-a-cursor", 10); err == nil {
			t.Fatal("ListForActor accepted a malformed cursor")
		}
	})

	token := uuid.Must(uuid.NewV7())
	if err := store.Insert(ctx, audit.Event{ID: uuid.Must(uuid.NewV7()), OrgID: &org, ActorID: &actor, ActorKind: audit.ActorKindUser,
		Action: "createHost", ObjectType: "host", ObjectID: "h1", Summary: "created", At: time.Now(), TokenID: &token}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ query, want string }{
		{"CountAuditEventsForOrg", "count audit events: "},
		{"ListAuditTokenNames", "list audit token names: "},
	} {
		t.Run(c.query, func(t *testing.T) {
			failer.Fail(c.query, 1)
			defer failer.Reset()
			if _, _, err := store.ListPage(ctx, org, audit.Filter{}, desc); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}
	t.Run("CountAuditEventsForActor", func(t *testing.T) {
		failer.Fail("CountAuditEventsForActor", 1)
		defer failer.Reset()
		if _, _, err := store.ListForActorPage(ctx, actor, audit.Filter{}, asc); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "count audit events: ") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("meta that no longer decodes", func(t *testing.T) {
		if _, err := d.Pool().Exec(ctx, `UPDATE audit_events SET meta = '[1]'::jsonb WHERE org_id = $1`, org); err != nil {
			t.Fatal(err)
		}
		if _, _, err := store.List(ctx, org, audit.Filter{}, "", 10); err == nil {
			t.Fatal("List read an event whose meta does not decode")
		}
		if _, _, err := store.ListPage(ctx, org, audit.Filter{}, desc); err == nil {
			t.Fatal("ListPage read an event whose meta does not decode")
		}
	})
}
