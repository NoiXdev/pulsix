package checks

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// failNthTx is a transaction whose failAt-th statement (1-based) fails
// with err; the others run on the embedded transaction, or succeed doing
// nothing when there is none.
type failNthTx struct {
	pgx.Tx
	failAt, calls int
	err           error
}

func (f *failNthTx) fail() bool { f.calls++; return f.calls == f.failAt }

func (f *failNthTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if f.fail() {
		return pgconn.CommandTag{}, f.err
	}
	if f.Tx == nil {
		return pgconn.CommandTag{}, nil
	}
	return f.Tx.Exec(ctx, sql, args...)
}

func (f *failNthTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if f.fail() {
		return nil, f.err
	}
	return f.Tx.Query(ctx, sql, args...)
}

func (f *failNthTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if f.fail() {
		return errRow{f.err}
	}
	return f.Tx.QueryRow(ctx, sql, args...)
}

type errRow struct{ err error }

func (r errRow) Scan(...any) error { return r.err }

var errRollBack = errors.New("roll the test transaction back")

// forgetFixture is one organization with a host whose disk "/" item has a
// current "used" reading, written inside tx.
func forgetFixture(t *testing.T) (*db.DB, uuid.UUID, uuid.UUID) {
	t.Helper()
	d := testdb.Open(t)
	ctx := context.Background()
	q := gen.New(d.Pool())
	org, err := q.CreateOrganization(ctx, gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: "checks-forget-steps", Name: "checks-forget-steps"})
	if err != nil {
		t.Fatal(err)
	}
	zone, err := q.CreateZone(ctx, gen.CreateZoneParams{ID: uuid.Must(uuid.NewV7()), OrgID: org.ID, Slug: "z", Name: "z"})
	if err != nil {
		t.Fatal(err)
	}
	host, err := q.CreateHost(ctx, gen.CreateHostParams{ID: uuid.Must(uuid.NewV7()), OrgID: org.ID, ZoneID: zone.ID, Name: "h", Facts: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	return d, org.ID, host.ID
}

func seedReading(ctx context.Context, tx pgx.Tx, org, host uuid.UUID) error {
	q := gen.New(tx)
	if err := q.UpsertCheckCurrent(ctx, gen.UpsertCheckCurrentParams{
		OrgID: org, HostID: host, CheckKey: "disk", Item: "/", Metric: "used", Value: float64Ptr(1), At: time.Now(),
	}); err != nil {
		return err
	}
	return q.MarkHostDirty(ctx, gen.MarkHostDirtyParams{OrgID: org, HostID: host})
}

// TestForgetStepsNameTheirFailure: every statement of an item's and a
// metric's forget reports its step, behind the statements that succeeded.
func TestForgetStepsNameTheirFailure(t *testing.T) {
	d, org, host := forgetFixture(t)
	ctx := db.WithOrgScope(context.Background(), org)
	boom := errors.New("connection reset")
	item := ItemRef{OrgID: org, HostID: host, CheckKey: "disk", Item: "/"}
	metric := MetricRef{OrgID: org, HostID: host, CheckKey: "disk", Item: "/", Metric: "used"}
	itemSteps := ForgetSteps{Proceed: func(ItemNewest) bool { return true }}
	metricSteps := MetricForgetSteps{Proceed: func(MetricNewest) bool { return true }}

	tests := []struct {
		name    string
		failAt  int
		forget  func(tx pgx.Tx) error
		wantMsg string
	}{
		{"item: lock", 1, func(tx pgx.Tx) error { return forgetItem(ctx, tx, item, itemSteps) }, "lock host evaluation: "},
		{"item: newest", 2, func(tx pgx.Tx) error { return forgetItem(ctx, tx, item, itemSteps) }, "read item newest: "},
		{"item: current", 3, func(tx pgx.Tx) error { return forgetItem(ctx, tx, item, itemSteps) }, "delete item current: "},
		{"item: probe current", 4, func(tx pgx.Tx) error { return forgetItem(ctx, tx, item, itemSteps) }, "delete item probe current: "},
		{"item: states", 5, func(tx pgx.Tx) error { return forgetItem(ctx, tx, item, itemSteps) }, "delete item states: "},
		{"item: state changes", 6, func(tx pgx.Tx) error { return forgetItem(ctx, tx, item, itemSteps) }, "delete item state changes: "},
		{"item: discovered item", 7, func(tx pgx.Tx) error { return forgetItem(ctx, tx, item, itemSteps) }, "delete discovered item: "},
		{"item: mark dirty", 8, func(tx pgx.Tx) error { return forgetItem(ctx, tx, item, itemSteps) }, "mark host dirty: "},
		{"metric: lock", 1, func(tx pgx.Tx) error { return forgetMetric(ctx, tx, metric, metricSteps) }, "lock host evaluation: "},
		{"metric: newest", 2, func(tx pgx.Tx) error { return forgetMetric(ctx, tx, metric, metricSteps) }, "read metric newest: "},
		{"metric: current", 3, func(tx pgx.Tx) error { return forgetMetric(ctx, tx, metric, metricSteps) }, "delete metric current: "},
		{"metric: probe current", 4, func(tx pgx.Tx) error { return forgetMetric(ctx, tx, metric, metricSteps) }, "delete metric probe current: "},
		{"metric: states", 5, func(tx pgx.Tx) error { return forgetMetric(ctx, tx, metric, metricSteps) }, "delete metric states: "},
		{"metric: state changes", 6, func(tx pgx.Tx) error { return forgetMetric(ctx, tx, metric, metricSteps) }, "delete metric state changes: "},
		{"metric: mark dirty", 7, func(tx pgx.Tx) error { return forgetMetric(ctx, tx, metric, metricSteps) }, "mark host dirty: "},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got error
			err := d.WithOrg(ctx, org, func(tx pgx.Tx) error {
				if err := seedReading(ctx, tx, org, host); err != nil {
					return err
				}
				f := &failNthTx{Tx: tx, failAt: tc.failAt, err: boom}
				got = tc.forget(f)
				if f.calls != tc.failAt {
					t.Errorf("%d statements ran; want it to stop at %d", f.calls, tc.failAt)
				}
				return errRollBack
			})
			if !errors.Is(err, errRollBack) {
				t.Fatalf("test transaction: %v", err)
			}
			if !errors.Is(got, boom) || !strings.HasPrefix(got.Error(), tc.wantMsg) {
				t.Fatalf("forget = %v; want %q… wrapping the driver's error", got, tc.wantMsg)
			}
		})
	}
}

// TestForgetReadsSurfaceFailures: the store's reads and its metric forget
// hand a database failure back, wrapped with the read it was.
func TestForgetReadsSurfaceFailures(t *testing.T) {
	d, org, host := forgetFixture(t)
	s := NewSQLStore(d)
	dead, cancel := context.WithCancel(db.WithOrgScope(context.Background(), org))
	cancel()
	tests := []struct {
		name, wantMsg string
		call          func() error
	}{
		{"forget metric", "forget metric: begin org-scoped transaction: ", func() error {
			_, err := s.ForgetMetric(dead, MetricRef{OrgID: org, HostID: host, CheckKey: "disk", Item: "/", Metric: "used"}, MetricForgetSteps{})
			return err
		}},
		{"forget item", "forget item: begin org-scoped transaction: ", func() error {
			_, err := s.ForgetItem(dead, ItemRef{OrgID: org, HostID: host, CheckKey: "disk", Item: "/"}, ForgetSteps{})
			return err
		}},
		{"expired items", "list expired items: ", func() error { _, err := s.ExpiredItems(dead, time.Now(), time.Hour, 10); return err }},
		{"expired metrics", "list expired metrics: ", func() error { _, err := s.ExpiredMetrics(dead, time.Hour, 10); return err }},
		{"items of a check", "list items of check: ", func() error { _, err := s.ItemsOfCheck(dead, org, host, "disk"); return err }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.call(); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tc.wantMsg) {
				t.Fatalf("err = %v; want %q… wrapping context.Canceled", err, tc.wantMsg)
			}
		})
	}
}

// TestItemsOfCheckListsTheCheck'sItems: the items a check has current
// values for on the host, and none of another check's.
func TestItemsOfCheckListsTheChecksItems(t *testing.T) {
	d, org, host := forgetFixture(t)
	ctx := db.WithOrgScope(context.Background(), org)
	if err := d.WithOrg(ctx, org, func(tx pgx.Tx) error {
		q := gen.New(tx)
		for _, r := range []struct{ key, item string }{{"disk", "/"}, {"disk", "/home"}, {"cpu", ""}} {
			if err := q.UpsertCheckCurrent(ctx, gen.UpsertCheckCurrentParams{
				OrgID: org, HostID: host, CheckKey: r.key, Item: r.item, Metric: "used", Value: float64Ptr(1), At: time.Now(),
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	got, err := NewSQLStore(d).ItemsOfCheck(ctx, org, host, "disk")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "/,/home" && strings.Join(got, ",") != "/home,/" {
		t.Fatalf("items = %q; want / and /home", got)
	}
}

// TestRetentionTransactionFailures: the retention transaction names a
// begin and a commit that fail, and a policy statement that fails names
// the step; nothing is changed.
func TestRetentionTransactionFailures(t *testing.T) {
	s := NewRetentionPolicySQLStore(testdb.Open(t))
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.InRetentionTx(dead, func(RetentionPolicyTx) error { return nil }); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "begin retention transaction: ") {
		t.Fatalf("begin = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := s.InRetentionTx(ctx, func(tx RetentionPolicyTx) error {
		cancel()
		// A read on the ended context fails, wrapped with the read.
		if _, _, err := tx.RetentionPolicy(ctx, "check_samples"); !errors.Is(err, context.Canceled) ||
			!strings.HasPrefix(err.Error(), "read the retention policy of check_samples: ") {
			t.Errorf("RetentionPolicy on an ended context = %v", err)
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "commit retention transaction: ") {
		t.Fatalf("commit = %v", err)
	}

	boom := errors.New("not the owner")
	for _, tc := range []struct {
		failAt  int
		wantMsg string
	}{{1, "remove: "}, {2, "add: "}} {
		f := &failNthTx{failAt: tc.failAt, err: boom}
		if err := (retentionPolicySQLTx{tx: f}).SetRetentionPolicy(context.Background(), "check_samples", 30); !errors.Is(err, boom) || !strings.HasPrefix(err.Error(), tc.wantMsg) {
			t.Fatalf("SetRetentionPolicy failing at %d = %v; want %q…", tc.failAt, err, tc.wantMsg)
		}
	}
}
