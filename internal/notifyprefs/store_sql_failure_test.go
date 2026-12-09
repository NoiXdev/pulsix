package notifyprefs_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/notifyprefs"
)

// TestStoreWrapsDatabaseFailures fails each statement of the store in turn
// (testdb.QueryFailer): the store hands the failure back wrapped with what
// it did, the driver's error still reachable; an unknown group stays
// ErrNotFound.
func TestStoreWrapsDatabaseFailures(t *testing.T) {
	failer := &testdb.QueryFailer{}
	st := notifyprefs.NewSQLStore(testdb.OpenTraced(t, failer))
	ctx := context.Background()
	id := uuid.New()
	cell := notifyprefs.Cell{Event: notifyprefs.EventAlertCritical, Kind: notifyprefs.KindInApp}

	if _, err := st.Group(ctx, id, id); !errors.Is(err, notifyprefs.ErrNotFound) {
		t.Fatalf("Group of an unknown id = %v, want ErrNotFound", err)
	}
	tests := []struct {
		name, query, want string
		call              func() error
	}{
		{"ForUser", "ListPersonalNotifyPrefsForUser", "list notification settings of person: ", func() error { _, err := st.ForUser(ctx, id); return err }},
		{"Memberships", "ListPersonalNotifyMemberships", "list notification memberships: ", func() error { _, err := st.Memberships(ctx, id); return err }},
		{"Groups", "ListPersonalNotifyGroups", "list notification groups: ", func() error { _, err := st.Groups(ctx, []uuid.UUID{id}); return err }},
		{"Group", "GetPersonalNotifyGroup", "get notification group: ", func() error { _, err := st.Group(ctx, id, id); return err }},
		{"Put", "UpsertPersonalNotifyPref", "save notification setting: ", func() error {
			return st.Put(ctx, notifyprefs.Rule{Layer: notifyprefs.LayerInstallation, Cell: cell, Enabled: true})
		}},
		{"Delete", "DeletePersonalNotifyPref", "delete notification setting: ", func() error {
			return st.Delete(ctx, notifyprefs.LayerInstallation, uuid.Nil, uuid.Nil, uuid.Nil, cell)
		}},
		{"Defaults", "ListPersonalNotifyDefaults", "list notification defaults: ", func() error { _, err := st.Defaults(ctx, id); return err }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			failer.Fail(tt.query, 1)
			defer failer.Reset()
			err := tt.call()
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tt.want) {
				t.Fatalf("error = %v, want one wrapping context.Canceled behind %q", err, tt.want)
			}
		})
	}
}
