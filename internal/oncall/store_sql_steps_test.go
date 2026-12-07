package oncall_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/oncall"
)

// TestStoreNamesEveryFailingStatement: each statement of a rotation's
// create, update, reads and resolution fails in turn (testdb.QueryFailer);
// the call answers behind that statement's wrap text and the rotation is
// as it was.
func TestStoreNamesEveryFailingStatement(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	ctx := context.Background()
	org := seedOrg(t, d)
	ch := seedChannel(t, d, org)
	s := oncall.NewSQLStore(d)
	now := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)
	in := func(name string) oncall.Input {
		return oncall.Input{Name: name, PeriodDays: 7, Anchor: now, Timezone: "UTC", Channels: []uuid.UUID{ch}}
	}
	rot, err := s.Create(ctx, org, uuid.New(), in("db"), now)
	if err != nil {
		t.Fatal(err)
	}
	create := func() error { _, err := s.Create(ctx, org, uuid.New(), in("web"), now); return err }
	update := func() error { _, err := s.Update(ctx, org, rot.ID, rot.Revision, in("db2"), now); return err }
	get := func() error { _, err := s.Get(ctx, org, rot.ID); return err }
	list := func() error { _, err := s.List(ctx, org); return err }
	resolve := func() error {
		tx, err := d.Begin(db.WithOrgScope(ctx, org))
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx) //nolint:errcheck // a read; nothing to keep
		_, _, err = s.Resolve(ctx, tx, org, rot.ID)
		return err
	}
	for _, c := range []struct {
		name, query, want string
		call              func() error
	}{
		{"create", "CreateRotation", "create rotation: ", create},
		{"create", "DeleteRotationChannels", "delete rotation channels: ", create},
		{"create", "InsertRotationChannels", "insert rotation channels: ", create},
		{"create", "ListRotationChannels", "list rotation channels: ", create},
		{"update", "UpdateRotation", "update rotation: ", update},
		{"update", "DeleteRotationChannels", "delete rotation channels: ", update},
		{"update", "GetRotation", "re-read updated rotation: ", update},
		{"update", "ListRotationChannels", "list rotation channels: ", update},
		{"get", "ListRotationChannels", "list rotation channels: ", get},
		{"list", "ListRotationChannels", "list rotation channels: ", list},
		{"resolve", "GetRotation", "resolve: get rotation: ", resolve},
		{"resolve", "ListRotationChannels", "list rotation channels: ", resolve},
		{"resolve", "ListExceptions", "resolve: list exceptions: ", resolve},
	} {
		t.Run(c.name+"/"+c.query, func(t *testing.T) {
			failer.Fail(c.query, 1)
			defer failer.Reset()
			err := c.call()
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}
	rots, err := s.List(ctx, org)
	if err != nil || len(rots) != 1 || rots[0].Name != "db" || rots[0].Revision != rot.Revision {
		t.Fatalf("rotations after the failures = %+v, %v", rots, err)
	}
}
