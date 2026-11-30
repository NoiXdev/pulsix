package jobs

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
)

// insertKeptRun inserts one queued run job marked keep_overrides (or not)
// whose payload is sealed overrides, check mode as given.
func (w *atomicWorld) insertKeptRun(t *testing.T, keep, check bool) Job {
	t.Helper()
	templateID := uuid.Must(uuid.NewV7())
	ref := uuid.Must(uuid.NewV7())
	j := Job{
		ID: uuid.Must(uuid.NewV7()), OrgID: w.org, ZoneID: testZone(t, w.d, w.org), Kind: KindRun, TemplateID: &templateID,
		HostIDs: []uuid.UUID{w.host}, Status: StatusQueued, RunGroupID: uuid.Must(uuid.NewV7()),
		CreatedAt: time.Now(), Trigger: TriggerWebhook, TriggerRef: &ref, KeepOverrides: keep, CheckMode: check,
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
