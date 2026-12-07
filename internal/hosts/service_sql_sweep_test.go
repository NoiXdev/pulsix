package hosts_test

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/assistantchange"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/hosts"
	"github.com/noixdev/pulsix/internal/hosts/selector"
	"github.com/noixdev/pulsix/internal/paging"
)

// TestServiceSurvivesADatabaseFailureAtEveryStep fails each statement of
// a host's life in turn (testdb.QueryFailer.Sweep), on the real store: a
// zone and a host are created by an assistant, edited, tagged, listed
// and queried; a connection test is recorded and its key pinned, read
// back and cleared; the host is deleted. Each run is a fresh
// organization. Every failed statement fails its call with the cause.
func TestServiceSurvivesADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	svc := hosts.NewService(hosts.NewSQLStore(d), time.Now)
	assistant := assistantchange.Actor{UserID: uuid.Must(uuid.NewV7()), Assistant: true}
	sel, err := selector.Parse("role=web")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	steps := failer.Sweep(t, func() func() error {
		n++
		org := seedOrg(t, gen.New(d.Pool()), "hosts-sweep-"+strconv.Itoa(n))
		ctx := db.WithOrgScope(context.Background(), org)
		return func() error {
			zone, err := svc.CreateZone(ctx, org, "fra", "fra")
			if err != nil {
				return err
			}
			h, err := svc.CreateHostBy(ctx, org, hosts.HostInput{Name: "web-1", Address: "10.0.0.1", ZoneID: zone.ID, Managed: true}, assistant)
			if err != nil {
				return err
			}
			if h, err = svc.UpdateHostBy(ctx, org, h.ID, h.Revision, hosts.HostInput{Name: "web-2", Address: "10.0.0.1", ZoneID: zone.ID, Managed: true, Monitored: true}, assistant); err != nil {
				return err
			}
			off := false
			if h, err = svc.SetCapabilitiesBy(ctx, org, h.ID, nil, &off, assistant); err != nil {
				return err
			}
			if _, err := svc.SetTags(ctx, org, h.ID, []hosts.Tag{{Key: "role", Value: "web"}}, nil); err != nil {
				return err
			}
			if _, err := svc.ListTags(ctx, org, h.ID); err != nil {
				return err
			}
			if _, err := svc.ListTagKeys(ctx, org); err != nil {
				return err
			}
			if _, _, err := svc.ListHosts(ctx, org, hosts.ListFilter{}, "", 10); err != nil {
				return err
			}
			if _, _, err := svc.ListHostsPage(ctx, org, hosts.ListFilter{}, paging.Page{Number: 1, Size: 10, Sort: "name"}); err != nil {
				return err
			}
			if _, err := svc.QueryHosts(ctx, org, sel); err != nil {
				return err
			}
			if _, err := svc.ListZones(ctx, org); err != nil {
				return err
			}
			if err := svc.RecordConnectionTest(ctx, org, h.ID, time.Now(), true, "SHA256:"+uuid.NewString(), "ssh-ed25519 AAAA", "", nil, nil); err != nil {
				return err
			}
			if _, err := svc.LatestTest(ctx, org, h.ID); err != nil {
				return err
			}
			if _, err := svc.PinStates(ctx, org, []uuid.UUID{h.ID}); err != nil {
				return err
			}
			if _, err := svc.PinnedKeys(ctx, org, []uuid.UUID{h.ID}); err != nil {
				return err
			}
			if _, err := svc.ChangedHosts(ctx, org, []uuid.UUID{h.ID}); err != nil {
				return err
			}
			if err := svc.ClearHostKey(ctx, org, h.ID); err != nil {
				return err
			}
			if _, err := svc.HostsDueForRetest(ctx, org, time.Now()); err != nil {
				return err
			}
			return svc.DeleteHost(ctx, org, h.ID)
		}
	}, func(step int, err error) {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("step %d failed (%.80s): %v does not carry the failure", step, failer.FailedSQL(), err)
		}
	})
	if steps < 30 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
}
