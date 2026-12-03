package statuspages_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/statuspages"
)

// TestStoreSurfacesDatabaseFailures: every call hands a database failure
// back, named, instead of an empty answer, a not-found or a half write.
func TestStoreSurfacesDatabaseFailures(t *testing.T) {
	s := statuspages.NewSQLStore(testdb.Open(t))
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	org, page, id := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	ids := []uuid.UUID{id}
	comp := statuspages.Component{ID: id, OrgID: org, PageID: page}
	tests := []struct {
		name, wantMsg string
		call          func() error
	}{
		{"LockPage", "lock status page: ", func() error { return s.LockPage(dead, org, page) }},
		{"LockPages", "lock status pages of organization: ", func() error { return s.LockPages(dead, org) }},
		{"CountPages", "count status pages: ", func() error { _, err := s.CountPages(dead, org); return err }},
		{"CreatePage", "create status page: ", func() error {
			_, err := s.CreatePage(dead, statuspages.Page{ID: page, OrgID: org, Slug: "s", Name: "n"})
			return err
		}},
		{"ListPages", "list status pages: ", func() error { _, err := s.ListPages(dead, org); return err }},
		{"GetPage", "get status page: ", func() error { _, err := s.GetPage(dead, org, page); return err }},
		{"UpdatePage", "update status page: ", func() error { _, err := s.UpdatePage(dead, statuspages.Page{ID: page, OrgID: org}); return err }},
		{"DeletePage", "delete status page: ", func() error { return s.DeletePage(dead, org, page) }},
		{"CountSections", "count status page sections: ", func() error { _, err := s.CountSections(dead, org, page); return err }},
		{"CreateSection", "create status page section: ", func() error {
			_, err := s.CreateSection(dead, org, statuspages.Section{ID: id, PageID: page})
			return err
		}},
		{"ListSections", "list status page sections: ", func() error { _, err := s.ListSections(dead, org, page); return err }},
		{"UpdateSection", "update status page section: ", func() error {
			_, err := s.UpdateSection(dead, org, statuspages.Section{ID: id, PageID: page})
			return err
		}},
		{"DeleteSection", "delete status page section: ", func() error { return s.DeleteSection(dead, org, page, id) }},
		{"SetSectionPosition", "position status page section: ", func() error { return s.SetSectionPosition(dead, org, page, id, 1) }},
		{"CountComponents", "count status components: ", func() error { _, err := s.CountComponents(dead, org, page); return err }},
		{"CreateComponent", "create status component: ", func() error { _, err := s.CreateComponent(dead, comp); return err }},
		{"ListComponents", "list status components: ", func() error { _, err := s.ListComponents(dead, org, page); return err }},
		{"GetComponent", "get status component: ", func() error { _, err := s.GetComponent(dead, org, page, id); return err }},
		{"UpdateComponent", "update status component: ", func() error { _, err := s.UpdateComponent(dead, comp); return err }},
		{"DeleteComponent", "delete status component: ", func() error { return s.DeleteComponent(dead, org, page, id) }},
		{"SetComponentPosition", "position status component: ", func() error { return s.SetComponentPosition(dead, org, page, id, 1) }},
		{"ComponentsForHost", "list status components of host: ", func() error { _, err := s.ComponentsForHost(dead, org, id); return err }},
		{"ComponentsForGroup", "list status components of group: ", func() error { _, err := s.ComponentsForGroup(dead, org, id); return err }},
		{"TargetHost", "read target host: ", func() error { _, _, err := s.TargetHost(dead, org, id); return err }},
		{"TargetGroup", "read target group: ", func() error { _, err := s.TargetGroup(dead, org, id); return err }},
		{"HostStates", "read host states: ", func() error { _, err := s.HostStates(dead, org, ids); return err }},
		{"CheckStates", "read check states: ", func() error { _, err := s.CheckStates(dead, org, ids, []string{"http"}); return err }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.call(); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tc.wantMsg) {
				t.Fatalf("err = %v; want %q… wrapping context.Canceled", err, tc.wantMsg)
			}
		})
	}
}

// TestStoreStateReadsWithNothingToRead: no hosts or no checks to read
// answer empty without a statement.
func TestStoreStateReadsWithNothingToRead(t *testing.T) {
	s := statuspages.NewSQLStore(testdb.Open(t))
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	org := uuid.Must(uuid.NewV7())
	if got, err := s.HostStates(dead, org, nil); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("HostStates(none) = %v, %v; want an empty map", got, err)
	}
	if got, err := s.CheckStates(dead, org, []uuid.UUID{org}, nil); err != nil || got != nil {
		t.Fatalf("CheckStates(no checks) = %v, %v; want nothing", got, err)
	}
}
