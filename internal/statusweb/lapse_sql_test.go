package statusweb_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/statuspages"
	"github.com/noixdev/pulsix/internal/statusweb"
)

// TestLapsedDomainStopsRoutingAfter30Days (fix round 2, N1): a domain
// verified once and given up keeps the web interface away from its host
// for DomainLapseRouting after it lapsed, then the host is any host
// again; a removed claim stops routing at once.
func TestLapsedDomainStopsRoutingAfter30Days(t *testing.T) {
	ctx := context.Background()
	d := testdb.Open(t)
	org := uuid.Must(uuid.NewV7())
	if _, err := d.Pool().Exec(ctx, `INSERT INTO organizations (id, slug, name) VALUES ($1, 'org-lapse', 'Org')`, org); err != nil {
		t.Fatal(err)
	}
	scoped := db.WithOrgScope(ctx, org)
	store := statuspages.NewSQLStore(d)
	lapsedAt := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	now := lapsedAt
	svc := statuspages.NewService(store, statuspages.NewEvaluator(store, groupMembers{}, noMaintenance{}), statuspages.Addresses{},
		statuspages.WithClock(func() time.Time { return now }))
	page, err := svc.CreatePage(scoped, org, statuspages.PageInput{Name: "Lapse", Slug: "lapse-page"})
	if err != nil {
		t.Fatal(err)
	}
	doms := statuspages.NewDomains(statuspages.DomainsDeps{Store: store, Resolver: &leakResolver{}})
	_, claim, _, err := doms.Set(scoped, org, page.ID, "status.lapse.example")
	if err != nil {
		t.Fatal(err)
	}
	// Verified once, then given up at lapsedAt.
	claim.CheckedAt, claim.UnverifiedAt, claim.Failures, claim.LastResult = &lapsedAt, &lapsedAt, 3, statuspages.DomainNotFound
	if err := store.InTx(scoped, org, func(ctx context.Context) error {
		_, err := store.SaveDomainCheck(ctx, claim, nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	host := "status.lapse.example"
	routed := func() bool { return statusweb.New(statusweb.Deps{Pages: svc, Domains: svc}).StatusHost(ctx, host) }
	for _, c := range []struct {
		after time.Duration
		want  bool
	}{
		{0, true},
		{29 * 24 * time.Hour, true},
		{statuspages.DomainLapseRouting - time.Minute, true},
		{statuspages.DomainLapseRouting + time.Minute, false},
		{31 * 24 * time.Hour, false},
	} {
		now = lapsedAt.Add(c.after)
		if got := routed(); got != c.want {
			t.Errorf("%v after lapsing: routed %v, want %v", c.after, got, c.want)
		}
	}

	// Removed: the web interface answers the host again at once.
	now = lapsedAt.Add(24 * time.Hour)
	h := statusweb.New(statusweb.Deps{Pages: svc, Domains: svc})
	doms.OnChange(h.DomainsChanged)
	if !h.StatusHost(ctx, host) {
		t.Fatal("lapsed a day ago: not routed")
	}
	if _, _, err := doms.Remove(scoped, org, page.ID); err != nil {
		t.Fatal(err)
	}
	if h.StatusHost(ctx, host) {
		t.Fatal("removed: still routed")
	}
}
