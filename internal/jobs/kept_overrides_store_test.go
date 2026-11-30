package jobs

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
)

// seedTrigger inserts a webhook trigger (with the playbook and template it
// runs) and returns its id: the source kept values come from.
func (w *atomicWorld) seedTrigger(t *testing.T) uuid.UUID {
	t.Helper()
	return w.seedSource(t, `INSERT INTO job_triggers (id, org_id, kind, template_id, name, preset, auth, signature_header, secret, rate_limit)
		  VALUES ($1, $2, 'template_run', $3, $4, 'pulsix', 'hmac', 'X-Signature', '\x04', '{}')`)
}

// seedSchedule is seedTrigger for a schedule.
func (w *atomicWorld) seedSchedule(t *testing.T) uuid.UUID {
	t.Helper()
	return w.seedSource(t, `INSERT INTO schedules (id, org_id, template_id, name, mode, cron, timezone, guards)
		  VALUES ($1, $2, $3, $4, 'cron', '0 3 * * *', 'UTC', '{}')`)
}

// seedSource inserts a playbook, a template and, with insert ($1 id, $2
// org, $3 template, $4 name), what runs it; it returns the latter's id.
func (w *atomicWorld) seedSource(t *testing.T, insert string) uuid.UUID {
	t.Helper()
	scoped := db.WithOrgScope(context.Background(), w.org)
	playbook, template, source := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO playbooks (id, org_id, inline, source) VALUES ($1, $2, 'x', 'editor')`, []any{playbook, w.org}},
		{`INSERT INTO job_templates (id, org_id, name, playbook_id, scope) VALUES ($1, $2, $3, $4, '{}')`, []any{template, w.org, "t-" + template.String(), playbook}},
		{insert, []any{source, w.org, template, "src-" + source.String()}},
	} {
		if _, err := w.d.Exec(scoped, stmt.sql, stmt.args...); err != nil {
			t.Fatal(err)
		}
	}
	return source
}

// insertKeptRun inserts one queued run job of a webhook trigger that
// exists, marked keep_overrides (or not), whose payload is sealed
// overrides, check mode as given.
func (w *atomicWorld) insertKeptRun(t *testing.T, keep, check bool) Job {
	t.Helper()
	ref := w.seedTrigger(t)
	return w.insertKeptRunFrom(t, keep, check, ref, nil)
}

// insertKeptRunFrom is insertKeptRun with the source ref and the cap a
// retry inherits (nil: none).
func (w *atomicWorld) insertKeptRunFrom(t *testing.T, keep, check bool, ref uuid.UUID, keptCap *time.Time) Job {
	t.Helper()
	templateID := uuid.Must(uuid.NewV7())
	j := Job{
		ID: uuid.Must(uuid.NewV7()), OrgID: w.org, ZoneID: testZone(t, w.d, w.org), Kind: KindRun, TemplateID: &templateID,
		HostIDs: []uuid.UUID{w.host}, Status: StatusQueued, RunGroupID: uuid.Must(uuid.NewV7()),
		CreatedAt: time.Now(), Trigger: TriggerWebhook, TriggerRef: &ref, KeepOverrides: keep, CheckMode: check,
		OverridesKeptCap: keptCap,
	}
	if keep {
		j.OverridesSourceRef = &ref
	}
	payload, err := json.Marshal(RunOverrides{ExtraVars: map[string]any{"branch": "main"}, Untrusted: true, UntrustedSource: UntrustedFromWebhook})
	if err != nil {
		t.Fatal(err)
	}
	if err := NewSQLStore(w.d).CreateJob(db.WithOrgScope(context.Background(), w.org), j, mustSeal(w.q.box, w.org, j.ID, payload)); err != nil {
		t.Fatal(err)
	}
	return j
}

// failedStats are a run's stats that name the world's host failed.
func (w *atomicWorld) failedStats() json.RawMessage {
	return json.RawMessage(`{"failed_hosts":["` + w.host.String() + `"],"unreachable_hosts":[]}`)
}

// keptUntil reads a job's overrides_kept_until and finished_at.
func (w *atomicWorld) keptUntil(t *testing.T, id uuid.UUID) (until, finished *time.Time) {
	t.Helper()
	if err := w.d.Pool().QueryRow(context.Background(),
		`SELECT overrides_kept_until, finished_at FROM jobs WHERE id = $1`, id).Scan(&until, &finished); err != nil {
		t.Fatal(err)
	}
	return until, finished
}

// TestTerminateKeepsRetryOverrides is backlog 2.55 R1/R2 (Review Focus
// 1): a run marked keep_overrides that ends failed or error keeps its
// sealed payload until finished_at + KeptOverridesFor; one that succeeds
// or is cancelled, an unmarked one and a dry run are wiped as before.
func TestTerminateKeepsRetryOverrides(t *testing.T) {
	w := newAtomicWorld(t, "jobs-kept-overrides")
	failed := json.RawMessage(`{"failed_hosts":["` + w.host.String() + `"],"unreachable_hosts":[]}`)
	unreachable := json.RawMessage(`{"failed_hosts":[],"unreachable_hosts":["` + w.host.String() + `"]}`)
	cases := []struct {
		name        string
		keep, check bool
		status      Status
		stats       json.RawMessage
		kept        bool
	}{
		{"failed", true, false, StatusFailed, failed, true},
		{"error", true, false, StatusError, failed, true},
		{"unreachable only", true, false, StatusFailed, unreachable, true},
		{"succeeded", true, false, StatusSucceeded, failed, false},
		{"cancelled", true, false, StatusCancelled, failed, false},
		{"not marked", false, false, StatusFailed, failed, false},
		{"dry run", true, true, StatusFailed, failed, false},
		// Fix round 1 F1: nothing to retry, nothing kept.
		{"error without stats", true, false, StatusError, nil, false},
		{"no failed host", true, false, StatusFailed, json.RawMessage(`{"failed_hosts":[],"unreachable_hosts":[]}`), false},
		{"failed hosts not a list", true, false, StatusFailed, json.RawMessage(`{"failed_hosts":"web1"}`), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			j := w.insertKeptRun(t, c.keep, c.check)
			if _, err := w.q.terminate(context.Background(), terminalTransition{
				jobID: j.ID, status: c.status, stats: c.stats, from: []Status{StatusQueued},
			}); err != nil {
				t.Fatal(err)
			}
			status, payload := w.jobState(t, j.ID)
			until, finished := w.keptUntil(t, j.ID)
			if status != c.status || payload != c.kept || (until != nil) != c.kept {
				t.Fatalf("status=%s payload=%v kept until=%v, want %s kept=%v", status, payload, until, c.status, c.kept)
			}
			if c.kept {
				if d := until.Sub(*finished) - KeptOverridesFor; d < -time.Millisecond || d > time.Millisecond {
					t.Fatalf("kept until %v, want finished_at %v + %v", until, finished, KeptOverridesFor)
				}
				// A second clear (a repeated cancel's hook) leaves it kept.
				w.q.ClearTerminalPayload(context.Background(), j.ID)
				if _, payload := w.jobState(t, j.ID); !payload {
					t.Fatal("a second clear wiped a kept payload")
				}
			}
		})
	}
}

// TestSweepWipesExpiredKeptOverrides is backlog 2.55 R1 (Review Focus 3):
// the reaper's sweep wipes a kept payload whose time has passed, keeps one
// still in its window, and leaves the kept time as the record of it.
func TestSweepWipesExpiredKeptOverrides(t *testing.T) {
	w := newAtomicWorld(t, "jobs-kept-sweep")
	expired := w.insertKeptRun(t, true, false)
	current := w.insertKeptRun(t, true, false)
	for _, j := range []Job{expired, current} {
		if _, err := w.q.terminate(context.Background(), terminalTransition{jobID: j.ID, status: StatusFailed, stats: w.failedStats(), from: []Status{StatusQueued}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.d.Pool().Exec(context.Background(),
		`UPDATE jobs SET overrides_kept_until = now() - interval '1 minute' WHERE id = $1`, expired.ID); err != nil {
		t.Fatal(err)
	}
	n, err := w.q.SweepKeptOverrides(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("swept %d, want 1", n)
	}
	if _, payload := w.jobState(t, expired.ID); payload {
		t.Fatal("an expired kept payload survived the sweep")
	}
	if until, _ := w.keptUntil(t, expired.ID); until == nil {
		t.Fatal("the sweep dropped the kept time")
	}
	if _, payload := w.jobState(t, current.ID); !payload {
		t.Fatal("the sweep wiped a payload still in its window")
	}
}

// TestReaperSweepWipesExpiredKeptOverrides is fix round 1 F3: the
// reaper's pass is what wipes an expired kept payload, so losing the call
// fails here.
func TestReaperSweepWipesExpiredKeptOverrides(t *testing.T) {
	w := newAtomicWorld(t, "jobs-kept-reaper")
	j := w.insertKeptRun(t, true, false)
	if _, err := w.q.terminate(context.Background(), terminalTransition{jobID: j.ID, status: StatusFailed, stats: w.failedStats(), from: []Status{StatusQueued}}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.d.Pool().Exec(context.Background(),
		`UPDATE jobs SET overrides_kept_until = now() - interval '1 minute' WHERE id = $1`, j.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := NewReaper(w.q, time.Second, 0).Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, payload := w.jobState(t, j.ID); payload {
		t.Fatal("the reaper's sweep left an expired kept payload")
	}
}

// TestRetryKeepsNoLongerThanTheRunItRetries is fix round 1 F4: a retry
// keeping repeated values keeps them until the cap it inherited at the
// latest, and keeps nothing once the cap has passed, so a chain of retries
// holds them at most KeptOverridesFor after its first failure.
func TestRetryKeepsNoLongerThanTheRunItRetries(t *testing.T) {
	w := newAtomicWorld(t, "jobs-kept-cap")
	ref := w.seedTrigger(t)
	var capAt time.Time
	if err := w.d.Pool().QueryRow(context.Background(), `SELECT now() + interval '1 hour'`).Scan(&capAt); err != nil {
		t.Fatal(err)
	}
	capped := w.insertKeptRunFrom(t, true, false, ref, &capAt)
	if _, err := w.q.terminate(context.Background(), terminalTransition{jobID: capped.ID, status: StatusFailed, stats: w.failedStats(), from: []Status{StatusQueued}}); err != nil {
		t.Fatal(err)
	}
	if until, _ := w.keptUntil(t, capped.ID); until == nil || until.Sub(capAt).Abs() > time.Millisecond {
		t.Fatalf("kept until %v, want the inherited cap %v", until, capAt)
	}

	passed := capAt.Add(-2 * time.Hour)
	late := w.insertKeptRunFrom(t, true, false, ref, &passed)
	if _, err := w.q.terminate(context.Background(), terminalTransition{jobID: late.ID, status: StatusFailed, stats: w.failedStats(), from: []Status{StatusQueued}}); err != nil {
		t.Fatal(err)
	}
	if until, _ := w.keptUntil(t, late.ID); until != nil {
		t.Fatalf("kept until %v past its cap", until)
	}
	if _, payload := w.jobState(t, late.ID); payload {
		t.Fatal("a retry past its cap kept its payload")
	}
}

// TestSweepWipesKeptOverridesOfADeletedSource is fix round 1 F8: once the
// webhook trigger or schedule kept values came from is deleted, the
// reaper's sweep wipes what its runs and their retries kept and ends their
// kept time; a source that still exists keeps its runs' values.
func TestSweepWipesKeptOverridesOfADeletedSource(t *testing.T) {
	w := newAtomicWorld(t, "jobs-kept-source")
	trigger, schedule, other := w.seedTrigger(t), w.seedSchedule(t), w.seedTrigger(t)
	byTrigger := w.insertKeptRunFrom(t, true, false, trigger, nil)
	bySchedule := w.insertKeptRunFrom(t, true, false, schedule, nil)
	kept := w.insertKeptRunFrom(t, true, false, other, nil)
	for _, j := range []Job{byTrigger, bySchedule, kept} {
		if _, err := w.q.terminate(context.Background(), terminalTransition{jobID: j.ID, status: StatusFailed, stats: w.failedStats(), from: []Status{StatusQueued}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.d.Pool().Exec(context.Background(), `DELETE FROM job_triggers WHERE id = $1`, trigger); err != nil {
		t.Fatal(err)
	}
	if _, err := w.d.Pool().Exec(context.Background(), `DELETE FROM schedules WHERE id = $1`, schedule); err != nil {
		t.Fatal(err)
	}
	var now time.Time
	if err := w.d.Pool().QueryRow(context.Background(), `SELECT now()`).Scan(&now); err != nil {
		t.Fatal(err)
	}
	if _, err := w.q.SweepKeptOverrides(context.Background()); err != nil {
		t.Fatal(err)
	}
	for name, j := range map[string]Job{"deleted trigger": byTrigger, "deleted schedule": bySchedule} {
		if _, payload := w.jobState(t, j.ID); payload {
			t.Fatalf("%s: the kept payload survived", name)
		}
		if until, _ := w.keptUntil(t, j.ID); until == nil || until.After(now.Add(time.Minute)) {
			t.Fatalf("%s: kept until %v, want it ended", name, until)
		}
	}
	if _, payload := w.jobState(t, kept.ID); !payload {
		t.Fatal("the sweep wiped a run whose trigger still exists")
	}
}

// TestKeptRunNamesItsSource is fix round 2 N4: the schema refuses a run
// marked keep_overrides that names no source.
func TestKeptRunNamesItsSource(t *testing.T) {
	w := newAtomicWorld(t, "jobs-kept-check")
	templateID, ref := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	j := Job{
		ID: uuid.Must(uuid.NewV7()), OrgID: w.org, ZoneID: testZone(t, w.d, w.org), Kind: KindRun, TemplateID: &templateID,
		HostIDs: []uuid.UUID{w.host}, Status: StatusQueued, RunGroupID: uuid.Must(uuid.NewV7()),
		CreatedAt: time.Now(), Trigger: TriggerWebhook, TriggerRef: &ref, KeepOverrides: true,
	}
	if err := NewSQLStore(w.d).CreateJob(db.WithOrgScope(context.Background(), w.org), j, nil); err == nil {
		t.Fatal("a kept run without a source was stored")
	}
}

// TestKeptOverridesOfADeletedSourceAreNotRead is fix round 2 N1: the
// retry's read checks that the schedule or trigger the values came from
// still exists; once it is gone, nothing is kept and the payload is wiped
// and its kept time ended right there, without waiting for the sweep.
func TestKeptOverridesOfADeletedSourceAreNotRead(t *testing.T) {
	w := newAtomicWorld(t, "jobs-kept-read-source")
	svc := NewService(NewSQLStore(w.d), w.q, fakeTemplates{}, nil, nil, nil, fakeBox{}, time.Now, nil)
	scoped := db.WithOrgScope(context.Background(), w.org)
	trigger := w.seedTrigger(t)
	j := w.insertKeptRunFrom(t, true, false, trigger, nil)
	if _, err := w.q.terminate(context.Background(), terminalTransition{jobID: j.ID, status: StatusFailed, stats: w.failedStats(), from: []Status{StatusQueued}}); err != nil {
		t.Fatal(err)
	}
	if ov, err := svc.KeptOverrides(scoped, w.org, j.ID); err != nil || ov == nil || ov.ExtraVars["branch"] != "main" {
		t.Fatalf("while the trigger exists: %+v, %v", ov, err)
	}
	if _, err := w.d.Pool().Exec(context.Background(), `DELETE FROM job_triggers WHERE id = $1`, trigger); err != nil {
		t.Fatal(err)
	}
	if ov, err := svc.KeptOverrides(scoped, w.org, j.ID); err != nil || ov != nil {
		t.Fatalf("after the trigger is deleted: %+v, %v; want nothing kept", ov, err)
	}
	if _, payload := w.jobState(t, j.ID); payload {
		t.Fatal("the read left the payload of a deleted trigger's run")
	}
	if until, _ := w.keptUntil(t, j.ID); until == nil || until.After(time.Now().Add(time.Minute)) {
		t.Fatalf("kept until %v, want it ended", until)
	}
}

// TestEndKeptOverrides is fix round 2 N2's store half: ending a job's
// kept values wipes its payload and ends its kept time.
func TestEndKeptOverrides(t *testing.T) {
	w := newAtomicWorld(t, "jobs-kept-end")
	j := w.insertKeptRun(t, true, false)
	if _, err := w.q.terminate(context.Background(), terminalTransition{jobID: j.ID, status: StatusFailed, stats: w.failedStats(), from: []Status{StatusQueued}}); err != nil {
		t.Fatal(err)
	}
	if err := NewSQLStore(w.d).EndKeptOverrides(db.WithOrgScope(context.Background(), w.org), w.org, j.ID); err != nil {
		t.Fatal(err)
	}
	if _, payload := w.jobState(t, j.ID); payload {
		t.Fatal("the payload survived its end")
	}
	if until, _ := w.keptUntil(t, j.ID); until == nil || until.After(time.Now().Add(time.Minute)) {
		t.Fatalf("kept until %v, want it ended", until)
	}
}
