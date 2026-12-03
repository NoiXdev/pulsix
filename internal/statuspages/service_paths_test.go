package statuspages_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/statuspages"
)

var errDown = errors.New("store down")

// failingStore is the SQL store with the failAt-th call (1-based, 0 for
// every call) of the method named fail answering errDown.
type failingStore struct {
	*statuspages.SQLStore
	fail   string
	failAt int
	calls  map[string]int
}

func (f *failingStore) hit(name string) error {
	f.calls[name]++
	if name == f.fail && (f.failAt == 0 || f.calls[name] == f.failAt) {
		return errDown
	}
	return nil
}

func (f *failingStore) LockPages(ctx context.Context, orgID uuid.UUID) error {
	if err := f.hit("LockPages"); err != nil {
		return err
	}
	return f.SQLStore.LockPages(ctx, orgID)
}

func (f *failingStore) CountPages(ctx context.Context, orgID uuid.UUID) (int, error) {
	if err := f.hit("CountPages"); err != nil {
		return 0, err
	}
	return f.SQLStore.CountPages(ctx, orgID)
}

func (f *failingStore) LockPage(ctx context.Context, orgID, pageID uuid.UUID) error {
	if err := f.hit("LockPage"); err != nil {
		return err
	}
	return f.SQLStore.LockPage(ctx, orgID, pageID)
}

func (f *failingStore) GetPage(ctx context.Context, orgID, id uuid.UUID) (statuspages.Page, error) {
	if err := f.hit("GetPage"); err != nil {
		return statuspages.Page{}, err
	}
	return f.SQLStore.GetPage(ctx, orgID, id)
}

func (f *failingStore) DeletePage(ctx context.Context, orgID, id uuid.UUID) error {
	if err := f.hit("DeletePage"); err != nil {
		return err
	}
	return f.SQLStore.DeletePage(ctx, orgID, id)
}

func (f *failingStore) CountSections(ctx context.Context, orgID, pageID uuid.UUID) (int, error) {
	if err := f.hit("CountSections"); err != nil {
		return 0, err
	}
	return f.SQLStore.CountSections(ctx, orgID, pageID)
}

func (f *failingStore) ListSections(ctx context.Context, orgID, pageID uuid.UUID) ([]statuspages.Section, error) {
	if err := f.hit("ListSections"); err != nil {
		return nil, err
	}
	return f.SQLStore.ListSections(ctx, orgID, pageID)
}

func (f *failingStore) SetSectionPosition(ctx context.Context, orgID, pageID, id uuid.UUID, pos int) error {
	if err := f.hit("SetSectionPosition"); err != nil {
		return err
	}
	return f.SQLStore.SetSectionPosition(ctx, orgID, pageID, id, pos)
}

func (f *failingStore) CountComponents(ctx context.Context, orgID, pageID uuid.UUID) (int, error) {
	if err := f.hit("CountComponents"); err != nil {
		return 0, err
	}
	return f.SQLStore.CountComponents(ctx, orgID, pageID)
}

func (f *failingStore) ListComponents(ctx context.Context, orgID, pageID uuid.UUID) ([]statuspages.Component, error) {
	if err := f.hit("ListComponents"); err != nil {
		return nil, err
	}
	return f.SQLStore.ListComponents(ctx, orgID, pageID)
}

func (f *failingStore) SetComponentPosition(ctx context.Context, orgID, pageID, id uuid.UUID, pos int) error {
	if err := f.hit("SetComponentPosition"); err != nil {
		return err
	}
	return f.SQLStore.SetComponentPosition(ctx, orgID, pageID, id, pos)
}

func (f *failingStore) TargetHost(ctx context.Context, orgID, hostID uuid.UUID) (string, bool, error) {
	if err := f.hit("TargetHost"); err != nil {
		return "", false, err
	}
	return f.SQLStore.TargetHost(ctx, orgID, hostID)
}

func (f *failingStore) TargetGroup(ctx context.Context, orgID, groupID uuid.UUID) (string, error) {
	if err := f.hit("TargetGroup"); err != nil {
		return "", err
	}
	return f.SQLStore.TargetGroup(ctx, orgID, groupID)
}

// TestServiceHandsStoreFailuresBack: each step of the page, section and
// component writes ends the write with the store's error when it fails.
// The service adds no context — the SQL store names the step — so each
// row asserts the error is the injected one, and that nothing changed.
func TestServiceHandsStoreFailuresBack(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "sp-fail")
	page := w.page(t, "sp-fail-page")
	host := w.host(t, "web", "server")
	group := w.group(t, "edge")
	sec, err := w.svc.CreateSection(w.ctx, w.org, page.ID, "Web")
	if err != nil {
		t.Fatal(err)
	}
	sec2, err := w.svc.CreateSection(w.ctx, w.org, page.ID, "Mail")
	if err != nil {
		t.Fatal(err)
	}
	c1 := w.component(t, page.ID, "Site", statuspages.Target{Kind: statuspages.TargetHost, HostID: host}, nil)
	c2 := w.component(t, page.ID, "Edge", statuspages.Target{Kind: statuspages.TargetGroup, GroupID: group}, nil)
	hostTarget := statuspages.ComponentInput{DisplayName: "Shop", Target: statuspages.Target{Kind: statuspages.TargetHost, HostID: host}}
	groupTarget := statuspages.ComponentInput{DisplayName: "Shop", Target: statuspages.Target{Kind: statuspages.TargetGroup, GroupID: group}}

	cases := []struct {
		name, fail string
		failAt     int
		call       func(*statuspages.Service) error
	}{
		{"create page: lock", "LockPages", 0, func(s *statuspages.Service) error {
			_, err := s.CreatePage(w.ctx, w.org, statuspages.PageInput{Name: "N", Slug: "sp-fail-new"})
			return err
		}},
		{"create page: count", "CountPages", 0, func(s *statuspages.Service) error {
			_, err := s.CreatePage(w.ctx, w.org, statuspages.PageInput{Name: "N", Slug: "sp-fail-new"})
			return err
		}},
		{"update page: lock", "LockPage", 0, func(s *statuspages.Service) error {
			_, _, err := s.UpdatePage(w.ctx, w.org, page.ID, statuspages.PageInput{Name: "Renamed", Slug: page.Slug})
			return err
		}},
		{"update page: read before", "GetPage", 0, func(s *statuspages.Service) error {
			_, _, err := s.UpdatePage(w.ctx, w.org, page.ID, statuspages.PageInput{Name: "Renamed", Slug: page.Slug})
			return err
		}},
		{"delete page", "DeletePage", 0, func(s *statuspages.Service) error {
			_, err := s.DeletePage(w.ctx, w.org, page.ID)
			return err
		}},
		{"list sections: page", "GetPage", 0, func(s *statuspages.Service) error {
			_, err := s.ListSections(w.ctx, w.org, page.ID)
			return err
		}},
		{"create section: count", "CountSections", 0, func(s *statuspages.Service) error {
			_, err := s.CreateSection(w.ctx, w.org, page.ID, "DNS")
			return err
		}},
		{"delete section: lock", "LockPage", 0, func(s *statuspages.Service) error {
			_, err := s.DeleteSection(w.ctx, w.org, page.ID, sec.ID)
			return err
		}},
		{"delete section: list", "ListSections", 0, func(s *statuspages.Service) error {
			_, err := s.DeleteSection(w.ctx, w.org, page.ID, sec.ID)
			return err
		}},
		{"reorder sections: lock", "LockPage", 0, func(s *statuspages.Service) error {
			_, err := s.ReorderSections(w.ctx, w.org, page.ID, []uuid.UUID{sec2.ID, sec.ID})
			return err
		}},
		{"reorder sections: list", "ListSections", 1, func(s *statuspages.Service) error {
			_, err := s.ReorderSections(w.ctx, w.org, page.ID, []uuid.UUID{sec2.ID, sec.ID})
			return err
		}},
		{"reorder sections: position", "SetSectionPosition", 2, func(s *statuspages.Service) error {
			_, err := s.ReorderSections(w.ctx, w.org, page.ID, []uuid.UUID{sec2.ID, sec.ID})
			return err
		}},
		{"list components: page", "GetPage", 0, func(s *statuspages.Service) error {
			_, err := s.ListComponents(w.ctx, w.org, page.ID)
			return err
		}},
		{"create component: lock", "LockPage", 0, func(s *statuspages.Service) error {
			_, err := s.CreateComponent(w.ctx, w.org, page.ID, hostTarget)
			return err
		}},
		{"create component: count", "CountComponents", 0, func(s *statuspages.Service) error {
			_, err := s.CreateComponent(w.ctx, w.org, page.ID, hostTarget)
			return err
		}},
		{"create component: host target", "TargetHost", 0, func(s *statuspages.Service) error {
			_, err := s.CreateComponent(w.ctx, w.org, page.ID, hostTarget)
			return err
		}},
		{"create component: group target", "TargetGroup", 0, func(s *statuspages.Service) error {
			_, err := s.CreateComponent(w.ctx, w.org, page.ID, groupTarget)
			return err
		}},
		{"update component: target", "TargetHost", 0, func(s *statuspages.Service) error {
			_, err := s.UpdateComponent(w.ctx, w.org, page.ID, c1.ID, hostTarget)
			return err
		}},
		{"reorder components: lock", "LockPage", 0, func(s *statuspages.Service) error {
			_, err := s.ReorderComponents(w.ctx, w.org, page.ID, []uuid.UUID{c2.ID, c1.ID})
			return err
		}},
		{"reorder components: list", "ListComponents", 1, func(s *statuspages.Service) error {
			_, err := s.ReorderComponents(w.ctx, w.org, page.ID, []uuid.UUID{c2.ID, c1.ID})
			return err
		}},
		{"reorder components: position", "SetComponentPosition", 2, func(s *statuspages.Service) error {
			_, err := s.ReorderComponents(w.ctx, w.org, page.ID, []uuid.UUID{c2.ID, c1.ID})
			return err
		}},
		{"preview: components", "ListComponents", 0, func(s *statuspages.Service) error {
			_, err := s.Preview(w.ctx, w.org, page.ID)
			return err
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fs := &failingStore{SQLStore: w.store, fail: c.fail, failAt: c.failAt, calls: map[string]int{}}
			svc := statuspages.NewService(fs, statuspages.NewEvaluator(w.store, w.groups, noMaintenance{}), statuspages.Addresses{BaseURL: "https://pulsix.example"})
			if err := c.call(svc); !errors.Is(err, errDown) {
				t.Fatalf("err = %v, want the store's error", err)
			}
		})
	}

	// Nothing above changed the page: its sections, components and their
	// order are as they were set up.
	secs, err := w.svc.ListSections(w.ctx, w.org, page.ID)
	if err != nil || len(secs) != 2 || secs[0].ID != sec.ID || secs[1].ID != sec2.ID {
		t.Fatalf("sections after the failures = %+v, %v", secs, err)
	}
	comps, err := w.svc.ListComponents(w.ctx, w.org, page.ID)
	if err != nil || len(comps) != 2 || comps[0].ID != c1.ID || comps[1].ID != c2.ID || comps[0].DisplayName != "Site" {
		t.Fatalf("components after the failures = %+v, %v", comps, err)
	}
}

// TestServiceRefusesInvalidPagesSectionsAndComponents: malformed input is
// refused before any write, and a component update keeps the target rules
// a create has.
func TestServiceRefusesInvalidPagesSectionsAndComponents(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "sp-refuse")
	page := w.page(t, "sp-refuse-page")
	server := w.host(t, "web", "server")
	laptop := w.host(t, "laptop", "client")
	c := w.component(t, page.ID, "Site", statuspages.Target{Kind: statuspages.TargetHost, HostID: server}, nil)

	refusals := map[string]func() error{
		"create page without a name": func() error {
			_, err := w.svc.CreatePage(w.ctx, w.org, statuspages.PageInput{Slug: "sp-x"})
			return err
		},
		"update page with a bad slug": func() error {
			_, _, err := w.svc.UpdatePage(w.ctx, w.org, page.ID, statuspages.PageInput{Name: "N", Slug: "Not A Slug!"})
			return err
		},
		"section without a title": func() error {
			_, err := w.svc.CreateSection(w.ctx, w.org, page.ID, "   ")
			return err
		},
		"component without a name": func() error {
			_, err := w.svc.CreateComponent(w.ctx, w.org, page.ID, statuspages.ComponentInput{Target: statuspages.Target{Kind: statuspages.TargetHost, HostID: server}})
			return err
		},
		"component update without a name": func() error {
			_, err := w.svc.UpdateComponent(w.ctx, w.org, page.ID, c.ID, statuspages.ComponentInput{Target: statuspages.Target{Kind: statuspages.TargetHost, HostID: server}})
			return err
		},
		"component update onto a client device": func() error {
			_, err := w.svc.UpdateComponent(w.ctx, w.org, page.ID, c.ID, statuspages.ComponentInput{DisplayName: "Site", Target: statuspages.Target{Kind: statuspages.TargetHost, HostID: laptop}})
			return err
		},
	}
	for name, call := range refusals {
		if err := call(); !errors.Is(err, statuspages.ErrInvalidInput) {
			t.Errorf("%s: err = %v, want ErrInvalidInput", name, err)
		}
	}
	got, err := w.svc.ListComponents(w.ctx, w.org, page.ID)
	if err != nil || len(got) != 1 || got[0].Target.HostID != server || got[0].DisplayName != "Site" {
		t.Fatalf("components after the refusals = %+v, %v", got, err)
	}
}

// TestCreateComponentHoldsThePageLimit: a page holds at most
// MaxComponentsPerPage components.
func TestCreateComponentHoldsThePageLimit(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "sp-limit")
	page := w.page(t, "sp-limit-page")
	host := w.host(t, "web", "server")
	if _, err := w.d.Pool().Exec(bg, `INSERT INTO status_components (id, org_id, page_id, display_name, position, target_kind, host_id)
		SELECT gen_random_uuid(), $1, $2, 'c' || n, n, 'host', $3 FROM generate_series(1, $4::int) AS n`,
		w.org, page.ID, host, statuspages.MaxComponentsPerPage); err != nil {
		t.Fatal(err)
	}
	_, err := w.svc.CreateComponent(w.ctx, w.org, page.ID, statuspages.ComponentInput{DisplayName: "One more", Target: statuspages.Target{Kind: statuspages.TargetHost, HostID: host}})
	if !errors.Is(err, statuspages.ErrInvalidInput) {
		t.Fatalf("err = %v, want ErrInvalidInput", err)
	}
}
