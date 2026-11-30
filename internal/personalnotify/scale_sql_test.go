package personalnotify

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/notifyprefs"
)

// seedHeld gives w's organization n snoozed alerts with an opening each
// and a held ledger row for it, never checked; the openings' `at` rises
// with i and they carry no recorded_at, so only the held re-check reads
// them. It returns the alert ids in that order.
func seedHeld(t *testing.T, f fixture, org, host uuid.UUID, n int) []uuid.UUID {
	t.Helper()
	rows, err := f.d.Pool().Query(bg, `
		WITH a AS (
			INSERT INTO alerts (id, org_id, host_id, scope, check_key, metric, opened_at, severity, peak_severity, severity_changed_at, snoozed_until)
			SELECT gen_random_uuid(), $1, $2, 'tuple', 'held', 'h' || i, now(), 'crit', 'crit', now(), now() + interval '1 hour'
			FROM generate_series(1, $3::int) AS i
			RETURNING id, metric
		), e AS (
			INSERT INTO alert_events (org_id, alert_id, at, kind, recorded_at)
			SELECT $1, a.id, now() - interval '3 hours' + substr(a.metric, 2)::int * interval '1 second', 'opened', NULL FROM a
			RETURNING id, alert_id, at
		), s AS (
			INSERT INTO personal_notify_alert_state (org_id, alert_event_id, state, decided_at)
			SELECT $1, e.id, 'held', now() FROM e
		)
		SELECT alert_id FROM e ORDER BY at`, org, host, n)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

// TestHeldReCheckRotates (fix round 1, F4): with more held rows than one
// re-check takes, rows that stay muted do not keep the others from being
// looked at — the longest unchecked go first — so an alert whose mute
// ended is announced by the second re-check at the latest.
func TestHeldReCheckRotates(t *testing.T) {
	w := newWorld(t, "rotate")
	ids := seedHeld(t, w.fixture, w.org, w.host, defaultBatch+2)
	last := ids[len(ids)-1]
	w.exec(`UPDATE alerts SET snoozed_until = now() - interval '1 minute' WHERE id = $1`, last)
	w.pass(t)
	if n := w.items(w.viewer, notifyprefs.EventAlertCritical); n != 0 {
		t.Fatalf("first re-check reached past its batch: %d items", n)
	}
	w.clock = w.clock.Add(HeldInterval)
	w.pass(t)
	if n := w.items(w.viewer, notifyprefs.EventAlertCritical); n != 1 {
		t.Fatalf("the unmuted alert was not announced by the second re-check: %d items", n)
	}
	if n := w.count(`SELECT count(*) FROM personal_notify_alert_state WHERE state = 'held'`); n != defaultBatch+1 {
		t.Fatalf("held rows = %d", n)
	}
}

// TestHeldRowsDoNotKeepOtherOrganizationsOut (fix round 1, F2): over five
// hundred held rows across several organizations, and one organization
// with a fresh event: one tick announces it.
func TestHeldRowsDoNotKeepOtherOrganizationsOut(t *testing.T) {
	w := newWorld(t, "fresh")
	for i, slug := range []string{"held-a", "held-b", "held-c"} {
		org := w.fixture.org(slug)
		seedHeld(t, w.fixture, org, w.fixture.host(org, w.zone(org), "web-"+string(rune('a'+i))), 200)
	}
	a := w.alert("crit")
	w.event(a, "opened")
	w.pass(t)
	if n := w.items(w.viewer, notifyprefs.EventAlertCritical); n != 1 {
		t.Fatalf("fresh organization: %d items", n)
	}
}

// TestABacklogIsWorkedOff (fix round 1, F2): an organization with more
// events than one pass takes stays a candidate until it has caught up,
// though the cursor moved past its events.
func TestABacklogIsWorkedOff(t *testing.T) {
	w := newWorld(t, "backlog")
	w.notifier.batch = 3
	for range 7 {
		w.event(w.alert("warn"), "opened")
	}
	done := func() int {
		return w.count(`SELECT count(*) FROM personal_notify_alert_state WHERE org_id = $1`, w.org)
	}
	for i, want := range []int{3, 6, 7} {
		w.pass(t)
		if got := done(); got != want {
			t.Fatalf("tick %d: %d events decided, want %d", i+1, got, want)
		}
	}
	if n := w.count(`SELECT count(*) FROM personal_notify_org_state WHERE org_id = $1 AND backlog`, w.org); n != 0 {
		t.Fatal("the backlog flag stayed set")
	}
}

// TestTheScanStartsAtTheCursor (fix round 1, F2): after a tick the
// installation-wide scan starts at the cursor (less its margin), so an
// undecided event recorded before that is no longer looked for; an
// organization flagged with a backlog is passed regardless.
func TestTheScanStartsAtTheCursor(t *testing.T) {
	w := newWorld(t, "cursor")
	w.pass(t)
	var cursor time.Time
	if err := w.d.Pool().QueryRow(bg, `SELECT scanned_to FROM personal_notify_cursor`).Scan(&cursor); err != nil {
		t.Fatalf("no cursor after a tick: %v", err)
	}
	a := w.alert("crit")
	w.exec(`INSERT INTO alert_events (org_id, alert_id, at, kind, recorded_at) VALUES ($1, $2, now(), 'opened', now() - interval '1 hour')`, w.org, a)
	w.pass(t)
	if n := w.items(w.viewer, notifyprefs.EventAlertCritical); n != 0 {
		t.Fatalf("an event behind the cursor was scanned: %d items", n)
	}
	w.exec(`INSERT INTO personal_notify_org_state (org_id, backlog) VALUES ($1, true)`, w.org)
	w.pass(t)
	if n := w.items(w.viewer, notifyprefs.EventAlertCritical); n != 1 {
		t.Fatalf("the backlog organization was not passed: %d items", n)
	}
}

// sqlTracer records the SQL of one named sqlc query and its arguments.
type sqlTracer struct {
	name string
	mu   sync.Mutex
	sql  string
	args []any
}

func (s *sqlTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, "-- name: "+s.name+" ") {
		s.mu.Lock()
		s.sql, s.args = data.SQL, data.Args
		s.mu.Unlock()
	}
	return ctx
}

func (s *sqlTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// TestTheCandidateScanUsesTheRecordedIndex (fix round 1, F2): the
// candidate query, as sqlc sends it, can range-scan alert_events by
// recorded_at (00156) instead of reading the table. Sequential scans are
// switched off so the planner shows whether an index fits at all on a
// table this small.
func TestTheCandidateScanUsesTheRecordedIndex(t *testing.T) {
	tr := &sqlTracer{name: "PersonalNotifyCandidates"}
	d := testdb.OpenTraced(t, tr)
	n := NewNotifier(d, alerts.NewSQLStore(d), nil, nil, nil, quiet)
	if err := n.Tick(bg); err != nil {
		t.Fatal(err)
	}
	tr.mu.Lock()
	sql, args := tr.sql, tr.args
	tr.mu.Unlock()
	if sql == "" {
		t.Fatal("the candidate query was not seen")
	}
	tx, err := d.Pool().Begin(bg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(bg) }()
	if _, err := tx.Exec(bg, `SET LOCAL enable_seqscan = off`); err != nil {
		t.Fatal(err)
	}
	rows, err := tx.Query(bg, "EXPLAIN "+sql, args...)
	if err != nil {
		t.Fatal(err)
	}
	lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	plan := strings.Join(lines, "\n")
	// Either index on recorded_at serves the range scan; which one the
	// planner prefers depends on the statistics of the moment, so the test
	// pins only that one of them is used and alert_events is never read in
	// full.
	if !strings.Contains(plan, "alert_events_recorded_idx") && !strings.Contains(plan, "alert_events_org_recorded_idx") {
		t.Fatalf("the candidate scan uses no recorded_at index:\n%s", plan)
	}
	if strings.Contains(plan, "Seq Scan on alert_events") {
		t.Fatalf("the candidate scan reads alert_events in full:\n%s", plan)
	}
}

// TestDeviceNoticesAreBatchedWithoutAChannel (fix round 1, F3): device
// notices go out at once, then at most every DeviceInterval while devices
// keep arriving, counting the devices, whatever the channel setting.
func TestDeviceNoticesAreBatchedWithoutAChannel(t *testing.T) {
	w := newWorld(t, "devices")
	q := NewQueue(w.d)
	queue := func(n int) {
		t.Helper()
		if err := q.Enqueue(bg, w.org, Notice{Event: notifyprefs.EventDeviceWaiting, Subject: Subject{Devices: n}, Link: "agents#waiting"}); err != nil {
			t.Fatal(err)
		}
	}
	devices := func() []int {
		rows, err := w.d.Pool().Query(bg, `SELECT (subject->>'devices')::int FROM personal_notify_items
			WHERE user_id = $1 AND event = 'device_waiting' AND NOT summary ORDER BY created_at`, w.operator)
		if err != nil {
			t.Fatal(err)
		}
		out, err := pgx.CollectRows(rows, pgx.RowTo[int])
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	queue(1)
	w.pass(t)
	if got := devices(); len(got) != 1 || got[0] != 1 {
		t.Fatalf("first device: %v", got)
	}
	for _, step := range []time.Duration{time.Minute, 4 * time.Minute, 3 * time.Minute} {
		w.clock = w.clock.Add(step)
		queue(2)
		w.pass(t)
	}
	if got := devices(); len(got) != 1 {
		t.Fatalf("within the interval: %v", got)
	}
	w.clock = w.clock.Add(DeviceInterval)
	w.pass(t)
	if got := devices(); len(got) != 2 || got[1] != 6 {
		t.Fatalf("after the interval: %v, want a second notice for 6 devices", got)
	}
	if n := w.count(`SELECT count(*) FROM personal_notify_items WHERE event = 'device_waiting' AND summary`); n != 0 {
		t.Fatalf("device notices folded into %d summaries", n)
	}
	if n := w.count(`SELECT count(*) FROM personal_notify_queue`); n != 0 {
		t.Fatalf("queue left = %d", n)
	}
}
