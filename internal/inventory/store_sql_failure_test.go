package inventory_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/inventory"
)

// TestSQLStoreSurfacesDatabaseFailures: every read and write hands a
// database failure back, wrapped with what it did, instead of an empty
// tree or a silent success.
func TestSQLStoreSurfacesDatabaseFailures(t *testing.T) {
	s := inventory.NewSQLStore(testdb.Open(t))
	dead, cancel := context.WithCancel(ctx)
	cancel()
	org, id := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	g := inventory.Group{ID: id, OrgID: org, Name: "x"}
	m := inventory.Membership{GroupID: id, HostID: id, OrgID: org}
	tests := []struct {
		name string
		want string // the store's own wrap prefix
		call func() error
	}{
		{"WithTreeLock", "begin org-scoped transaction: ", func() error { return s.WithTreeLock(dead, org, func(inventory.Store) error { return nil }) }},
		{"CreateGroup", "create group: ", func() error { _, err := s.CreateGroup(dead, g); return err }},
		{"GetGroup", "get group: ", func() error { _, err := s.GetGroup(dead, org, id); return err }},
		{"ListGroups", "list groups: ", func() error { _, err := s.ListGroups(dead, org); return err }},
		{"UpdateGroup", "update group: ", func() error { _, err := s.UpdateGroup(dead, g); return err }},
		{"DeleteGroup", "delete group: ", func() error { return s.DeleteGroup(dead, org, id) }},
		{"MemberCounts", "count group members: ", func() error { _, err := s.MemberCounts(dead, org); return err }},
		{"PutMembership", "put membership: ", func() error { _, _, err := s.PutMembership(dead, m); return err }},
		{"UpdateMembership", "update membership: ", func() error { _, err := s.UpdateMembership(dead, m); return err }},
		{"GetMembership", "get membership: ", func() error { _, err := s.GetMembership(dead, org, id, id); return err }},
		{"GetMembershipForUpdate", "lock membership: ", func() error { _, err := s.GetMembershipForUpdate(dead, org, id, id); return err }},
		{"DeleteMembership", "delete membership: ", func() error { return s.DeleteMembership(dead, org, id, id) }},
		{"ListMemberships", "list memberships: ", func() error { _, err := s.ListMemberships(dead, org); return err }},
		{"ListGroupMembers", "list group members: ", func() error { _, err := s.ListGroupMembers(dead, org, id); return err }},
		{"ListHostMemberships", "list host memberships: ", func() error { _, err := s.ListHostMemberships(dead, org, id); return err }},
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

// TestSQLStoreRefusesUnencodableVars: vars that cannot be stored are
// refused before the write.
func TestSQLStoreRefusesUnencodableVars(t *testing.T) {
	s := inventory.NewSQLStore(testdb.Open(t))
	org, id := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	bad := map[string]any{"ch": make(chan int)}
	if _, err := s.CreateGroup(ctx, inventory.Group{ID: id, OrgID: org, Name: "x", Vars: bad}); err == nil {
		t.Fatal("CreateGroup() error = nil, want an encoding error")
	}
	if _, _, err := s.PutMembership(ctx, inventory.Membership{GroupID: id, HostID: id, OrgID: org, Vars: bad}); err == nil {
		t.Fatal("PutMembership() error = nil, want an encoding error")
	}
	if _, err := s.UpdateMembership(ctx, inventory.Membership{GroupID: id, HostID: id, OrgID: org, Vars: bad}); err == nil {
		t.Fatal("UpdateMembership() error = nil, want an encoding error")
	}
}
