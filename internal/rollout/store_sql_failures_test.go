package rollout_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/rollout"
)

// TestSQLStoreUnknownRows: the store's answers for a link, a pairing code
// or a device the organization does not have are ErrNotFound (the API's
// 404), and a host that is no device is not waiting.
func TestSQLStoreUnknownRows(t *testing.T) {
	w := newWorld(t, "rollout-store-unknown")
	s := rollout.NewSQLStore(w.d)
	unknown := uuid.New()
	for name, err := range map[string]error{
		"consume pairing": func() error { _, err := s.ConsumePairing(w.ctx, w.org, []byte("no such code"), time.Now()); return err }(),
		"lock link":       func() error { _, _, err := s.LockLink(w.ctx, w.org, unknown, time.Now()); return err }(),
		"approve":         s.Approve(w.ctx, w.org, unknown, &w.user),
	} {
		if !errors.Is(err, rollout.ErrNotFound) {
			t.Errorf("%s of an unknown row = %v, want ErrNotFound", name, err)
		}
	}
	waiting, err := s.IsWaiting(w.ctx, w.org, unknown)
	if err != nil || waiting {
		t.Fatalf("IsWaiting of an unknown host = %v, %v; want false", waiting, err)
	}
}

// TestSQLStoreSurfacesDatabaseFailures: every read and write hands a
// database failure back, wrapped with what it did, rather than an empty
// answer.
func TestSQLStoreSurfacesDatabaseFailures(t *testing.T) {
	w := newWorld(t, "rollout-store-fail")
	s := rollout.NewSQLStore(w.d)
	ended, cancel := context.WithCancel(w.ctx)
	cancel()
	id := uuid.New()
	link := rollout.Link{ID: id, OrgID: w.org, Name: "staff", DisplayName: "Staff", ZoneID: w.zone, MaxDevices: 1, ExpiresAt: time.Now().Add(time.Hour)}
	for _, tc := range []struct {
		name    string
		call    func() error
		wantMsg string
	}{
		{"create link", func() error { _, err := s.CreateLink(ended, link); return err }, "create rollout link: "},
		{"list links", func() error { _, err := s.ListLinks(ended, w.org); return err }, "list rollout links: "},
		{"get link", func() error { _, err := s.GetLink(ended, w.org, id); return err }, "get rollout link: "},
		{"revoke link", func() error { _, err := s.RevokeLink(ended, w.org, id, &w.user); return err }, "revoke rollout link: "},
		{"delete leftovers", func() error { return s.DeleteLinkLeftovers(ended, w.org, id) }, "delete the link's unused tokens: "},
		{"open link", func() error { _, err := s.OpenLink(ended, id, time.Now()); return err }, "open rollout link: "},
		{"create pairing", func() error { return s.CreatePairing(ended, w.org, id, uuid.New(), []byte("h"), time.Now()) }, "begin org-scoped transaction: "},
		{"preview pairing", func() error { _, err := s.PreviewPairing(ended, []byte("h"), time.Now()); return err }, "preview pairing code: "},
		{"consume pairing", func() error { _, err := s.ConsumePairing(ended, w.org, []byte("h"), time.Now()); return err }, "consume pairing code: "},
		{"lock link", func() error { _, _, err := s.LockLink(ended, w.org, id, time.Now()); return err }, "lock rollout link: "},
		{"list waiting", func() error { _, err := s.ListWaiting(ended, w.org); return err }, "list waiting devices: "},
		{"lock waiting", func() error { _, err := s.LockWaiting(ended, w.org, id); return err }, "lock the waiting device: "},
		{"approve", func() error { return s.Approve(ended, w.org, id, &w.user) }, "approve device: "},
		{"consume slot", func() error { _, err := s.ConsumeSlot(ended, w.org, id, time.Now()); return err }, "consume device slot: "},
		{"host names", func() error { _, err := s.HostNamesWithPrefix(ended, w.org, "x"); return err }, "list host names: "},
		{"insert device", func() error { return s.InsertDevice(ended, w.org, id, id, true) }, "insert device: "},
		{"is waiting", func() error { _, err := s.IsWaiting(ended, w.org, id); return err }, "read waiting device: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call()
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tc.wantMsg) {
				t.Fatalf("err = %v, want context.Canceled with prefix %q", err, tc.wantMsg)
			}
		})
	}
}

// TestSQLStoreCreatePairingNamesTheInsert: a pairing code whose insert
// fails after the stale codes were cleared names the insert.
func TestSQLStoreCreatePairingNamesTheInsert(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	org, err := gen.New(d.Pool()).CreateOrganization(bg, gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: "rollout-pairing-step", Name: "x"})
	if err != nil {
		t.Fatal(err)
	}
	failer.Fail("CreateRolloutPairing", 1)
	err = rollout.NewSQLStore(d).CreatePairing(db.WithOrgScope(bg, org.ID), org.ID, uuid.New(), uuid.New(), []byte("h"), time.Now().Add(time.Hour))
	if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "create pairing code: ") {
		t.Fatalf("err = %v, want context.Canceled behind %q", err, "create pairing code: ")
	}
}
