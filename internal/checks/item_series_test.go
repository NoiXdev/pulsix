package checks_test

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checkplugins"
	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// itemsFixture is one host with an hour-aligned window ending now-ish, the
// service's clock pinned to its end so every sample is plausible.
type itemsFixture struct {
	svc      *checks.Service
	org      uuid.UUID
	host     uuid.UUID
	from, to time.Time
	scoped   context.Context
}

func newItemsFixture(t *testing.T, d *db.DB, slug string) itemsFixture {
	t.Helper()
	org := seedOrg(t, d, slug)
	host := seedHost(t, d, org, slug+"-host")
	from := time.Now().Add(-time.Hour).Truncate(time.Hour)
	to := from.Add(time.Hour)
	return itemsFixture{
		svc: checks.NewService(checks.NewSQLStore(d), fixedClock(to)),
		org: org, host: host, from: from, to: to,
		scoped: db.WithOrgScope(context.Background(), org),
	}
}

// sample is one observation of metric m on item at minute min of the window.
func (f itemsFixture) sample(item string, minute int, v float64) checks.Observation {
	return checks.Observation{HostID: f.host, CheckKey: "network", Item: item, Metric: "net.rx_bytes_per_s",
		At: f.from.Add(time.Duration(minute) * time.Minute), Value: f64(v)}
}

func (f itemsFixture) record(t *testing.T, obs ...checks.Observation) {
	t.Helper()
	if res, err := f.svc.RecordObservations(f.scoped, f.org, obs); err != nil || res.Accepted != len(obs) {
		t.Fatalf("ingest = %+v, err %v", res, err)
	}
}

func (f itemsFixture) query(buckets, limit int, agg checkplugins.Aggregate) checks.ItemsQuery {
	return checks.ItemsQuery{CheckKey: "network", Metric: "net.rx_bytes_per_s", From: f.from, To: f.to, Buckets: buckets, Limit: limit, Agg: agg}
}

// TestItemsOverlayTopNByPeak: the overlay keeps the items with the highest
// peak (the highest bucket average, not a raw sample), ties by name, and
// says how many items had data in the window.
func TestItemsOverlayTopNByPeak(t *testing.T) {
	f := newItemsFixture(t, testdb.Open(t), "items-overlay-top")
	f.record(t,
		// eth0 and eth2 tie at a peak of 50; eth1 peaks at 10.
		f.sample("eth0", 1, 50), f.sample("eth0", 31, 20),
		f.sample("eth1", 1, 10),
		f.sample("eth2", 31, 40), f.sample("eth2", 32, 60),
	)
	got, err := f.svc.ItemsOverlayForHost(f.scoped, f.org, f.host, f.query(2, 2, ""))
	if err != nil {
		t.Fatal(err)
	}
	if got.TotalItems != 3 {
		t.Fatalf("total = %d, want 3", got.TotalItems)
	}
	if len(got.Series) != 2 || got.Series[0].Item != "eth0" || got.Series[1].Item != "eth2" {
		t.Fatalf("series = %+v, want eth0 then eth2 (tie at peak 50, by name)", got.Series)
	}
	if got.Series[0].Peak != 50 || got.Series[1].Peak != 50 {
		t.Fatalf("peaks = %v, %v, want 50 each (eth2's bucket average of 40 and 60)", got.Series[0].Peak, got.Series[1].Peak)
	}
	if p := got.Series[0].Points; len(p) != 2 || p[0].Value != 50 || p[1].Value != 20 || !p[0].At.Before(p[1].At) {
		t.Fatalf("eth0 points = %+v, want 50 then 20, oldest first", p)
	}
	if p := got.Series[1].Points; len(p) != 1 || p[0].Value != 50 {
		t.Fatalf("eth2 points = %+v, want one bucket averaging 50", p)
	}
}

// TestItemsOverlayIgnoresWholeHostItem: the whole-host item "" is a
// summary next to the named items, not one of them.
func TestItemsOverlayIgnoresWholeHostItem(t *testing.T) {
	f := newItemsFixture(t, testdb.Open(t), "items-overlay-host")
	f.record(t, f.sample("", 1, 1000), f.sample("eth0", 1, 5), f.sample("eth1", 1, 6))
	got, err := f.svc.ItemsOverlayForHost(f.scoped, f.org, f.host, f.query(1, 10, ""))
	if err != nil {
		t.Fatal(err)
	}
	if got.TotalItems != 2 || len(got.Series) != 2 || got.Series[0].Item != "eth1" {
		t.Fatalf("overlay = %+v, want eth1 and eth0 only", got)
	}
	agg, err := f.svc.ItemsAggregateForHost(f.scoped, f.org, f.host, f.query(1, 0, checkplugins.AggSum))
	if err != nil {
		t.Fatal(err)
	}
	if agg.TotalItems != 2 || len(agg.Points) != 1 || agg.Points[0].Value != 11 {
		t.Fatalf("aggregate = %+v, want one bucket summing 5 and 6", agg)
	}
}

// TestItemsAggregateAveragesEachItemFirst pins backlog 3.164's aggregate
// semantics: each item is averaged within its bucket, and the fold runs
// across those per-item averages. eth0 reports four times as often as
// eth1; across raw samples the average would be (4*10+30)/5 = 14.
func TestItemsAggregateAveragesEachItemFirst(t *testing.T) {
	f := newItemsFixture(t, testdb.Open(t), "items-aggregate")
	f.record(t,
		f.sample("eth0", 1, 10), f.sample("eth0", 2, 10), f.sample("eth0", 3, 10), f.sample("eth0", 4, 10),
		f.sample("eth1", 5, 30),
		// A second bucket where only eth0 reported: the fold covers the
		// items present in that bucket.
		f.sample("eth0", 40, 7),
	)
	for _, c := range []struct {
		agg         checkplugins.Aggregate
		first, last float64
	}{
		{checkplugins.AggAvg, 20, 7},
		{checkplugins.AggSum, 40, 7},
		{checkplugins.AggMin, 10, 7},
		{checkplugins.AggMax, 30, 7},
	} {
		got, err := f.svc.ItemsAggregateForHost(f.scoped, f.org, f.host, f.query(2, 0, c.agg))
		if err != nil {
			t.Fatal(err)
		}
		if got.TotalItems != 2 || len(got.Points) != 2 || got.Points[0].Value != c.first || got.Points[1].Value != c.last {
			t.Fatalf("%s = %+v, want %v then %v over 2 items", c.agg, got, c.first, c.last)
		}
	}
}

// TestItemsSeriesSkipValuesBeyondTheBound: a value stored before ingest
// bounded them never reaches the fold, as in SeriesForHost.
func TestItemsSeriesSkipValuesBeyondTheBound(t *testing.T) {
	d := testdb.Open(t)
	f := newItemsFixture(t, d, "items-bound")
	f.record(t, f.sample("eth0", 1, 4), f.sample("eth1", 1, 6))
	if _, err := d.Pool().Exec(context.Background(),
		`UPDATE check_samples SET value = 'Infinity' WHERE host_id = $1 AND item = 'eth1'`, f.host); err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.ItemsAggregateForHost(f.scoped, f.org, f.host, f.query(1, 0, checkplugins.AggSum))
	if err != nil || len(got.Points) != 1 || got.Points[0].Value != 4 || math.IsInf(got.Points[0].Value, 0) {
		t.Fatalf("aggregate = %+v, %v, want only eth0's 4", got, err)
	}
}

// TestItemsSeriesOrgIsolation: another organization's host reads empty,
// for both folds.
func TestItemsSeriesOrgIsolation(t *testing.T) {
	d := testdb.Open(t)
	a := newItemsFixture(t, d, "items-iso-a")
	b := newItemsFixture(t, d, "items-iso-b")
	b.record(t, b.sample("eth0", 1, 1), b.sample("eth1", 1, 2))
	over, err := a.svc.ItemsOverlayForHost(a.scoped, a.org, b.host, a.query(1, 10, ""))
	if err != nil || over.TotalItems != 0 || len(over.Series) != 0 {
		t.Fatalf("orgA overlay of orgB's host = %+v, %v, want empty", over, err)
	}
	agg, err := a.svc.ItemsAggregateForHost(a.scoped, a.org, b.host, a.query(1, 0, checkplugins.AggSum))
	if err != nil || len(agg.Points) != 0 {
		t.Fatalf("orgA aggregate of orgB's host = %+v, %v, want empty", agg, err)
	}
}

// TestItemsQueryRejectsBadInput: the service's own guards, before any SQL.
func TestItemsQueryRejectsBadInput(t *testing.T) {
	svc := checks.NewService(newFakeStore())
	now := time.Now()
	good := checks.ItemsQuery{CheckKey: "network", Metric: "m", From: now.Add(-time.Hour), To: now, Buckets: 4, Limit: 10, Agg: checkplugins.AggSum}
	cases := map[string]func(q *checks.ItemsQuery){
		"no buckets":  func(q *checks.ItemsQuery) { q.Buckets = 0 },
		"empty range": func(q *checks.ItemsQuery) { q.To = q.From },
	}
	for name, mutate := range cases {
		q := good
		mutate(&q)
		if _, err := svc.ItemsOverlayForHost(context.Background(), uuid.New(), uuid.New(), q); !errors.Is(err, checks.ErrInvalidInput) {
			t.Errorf("overlay %s: err %v, want ErrInvalidInput", name, err)
		}
		if _, err := svc.ItemsAggregateForHost(context.Background(), uuid.New(), uuid.New(), q); !errors.Is(err, checks.ErrInvalidInput) {
			t.Errorf("aggregate %s: err %v, want ErrInvalidInput", name, err)
		}
	}
	for _, limit := range []int{0, checks.MaxOverlayItems + 1} {
		q := good
		q.Limit = limit
		if _, err := svc.ItemsOverlayForHost(context.Background(), uuid.New(), uuid.New(), q); !errors.Is(err, checks.ErrInvalidInput) {
			t.Errorf("overlay limit %d: err %v, want ErrInvalidInput", limit, err)
		}
	}
	q := good
	q.Agg = "median"
	if _, err := svc.ItemsAggregateForHost(context.Background(), uuid.New(), uuid.New(), q); !errors.Is(err, checks.ErrInvalidInput) {
		t.Errorf("aggregate median: err %v, want ErrInvalidInput", err)
	}
	// Valid input reaches the store (the fake answers empty).
	if got, err := svc.ItemsOverlayForHost(context.Background(), uuid.New(), uuid.New(), good); err != nil || len(got.Series) != 0 {
		t.Errorf("overlay = %+v, %v", got, err)
	}
	if got, err := svc.ItemsAggregateForHost(context.Background(), uuid.New(), uuid.New(), good); err != nil || len(got.Points) != 0 {
		t.Errorf("aggregate = %+v, %v", got, err)
	}
}
