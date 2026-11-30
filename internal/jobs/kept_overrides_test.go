package jobs_test

import (
	"encoding/base64"
	"encoding/json"
	"maps"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/jobs"
)

// TestEnqueueKeepOverrides is backlog 2.55 R2: a real run whose limit or
// extra vars a schedule or a webhook set (KeepForRetry) is marked to keep
// them for its retry; a run without values, a manual run's and a dry run's
// are not.
func TestEnqueueKeepOverrides(t *testing.T) {
	limit := "web*"
	ref := id7()
	cases := []struct {
		name string
		req  jobs.RunRequest
		want bool
	}{
		{"schedule extra vars", jobs.RunRequest{Trigger: jobs.TriggerSchedule, TriggerRef: &ref,
			Overrides: &jobs.RunOverrides{ExtraVars: map[string]any{"region": "eu"}, KeepForRetry: true}}, true},
		{"webhook limit only", jobs.RunRequest{Trigger: jobs.TriggerWebhook, TriggerRef: &ref,
			Overrides: &jobs.RunOverrides{Limit: &limit, Untrusted: true, UntrustedSource: jobs.UntrustedFromWebhook, KeepForRetry: true}}, true},
		{"schedule without values", jobs.RunRequest{Trigger: jobs.TriggerSchedule, TriggerRef: &ref,
			Overrides: &jobs.RunOverrides{KeepForRetry: true}}, false},
		{"values not marked", jobs.RunRequest{Trigger: jobs.TriggerManual,
			Overrides: &jobs.RunOverrides{ExtraVars: map[string]any{"region": "eu"}, Untrusted: true, UntrustedSource: jobs.UntrustedFromRunRequest}}, false},
		// Fix round 2 N4: values with no schedule or trigger behind them
		// are never kept.
		{"marked without a source", jobs.RunRequest{Trigger: jobs.TriggerManual,
			Overrides: &jobs.RunOverrides{ExtraVars: map[string]any{"region": "eu"}, KeepForRetry: true}}, false},
		{"dry run", jobs.RunRequest{Trigger: jobs.TriggerManual,
			Overrides: &jobs.RunOverrides{ExtraVars: map[string]any{"region": "eu"}, KeepForRetry: true, Check: true}}, false},
		{"no overrides", jobs.RunRequest{Trigger: jobs.TriggerManual}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newChainFixture(t)
			out, err := f.svc.EnqueueRunWith(ctx, f.org, f.tpl, c.req)
			if err != nil {
				t.Fatal(err)
			}
			for _, j := range out {
				if j.KeepOverrides != c.want || f.store.jobs[j.ID].j.KeepOverrides != c.want {
					t.Fatalf("keep overrides = %v (stored %v), want %v", j.KeepOverrides, f.store.jobs[j.ID].j.KeepOverrides, c.want)
				}
				// The first run of a chain has no cap; a kept one names its
				// schedule or trigger (fix round 1 F4, F8).
				if stored := f.store.jobs[j.ID].j; stored.OverridesKeptCap != nil || (stored.OverridesSourceRef != nil) != c.want ||
					(c.want && *stored.OverridesSourceRef != ref) {
					t.Fatalf("cap %v source %v, want no cap and source %v when kept", stored.OverridesKeptCap, stored.OverridesSourceRef, ref)
				}
			}
		})
	}
}

// TestEnqueueKeepOverridesSecretField is backlog 2.55 R3: a run whose
// extra vars set a secret-typed field of the template (only a person's
// schedule can) keeps nothing, at any depth; one that sets only plain
// fields keeps them.
func TestEnqueueKeepOverridesSecretField(t *testing.T) {
	ref := id7()
	cases := []struct {
		name string
		vars map[string]any
		want bool
	}{
		{"plain field", map[string]any{"region": "eu"}, true},
		{"secret field", map[string]any{"region": "eu", "token": "s3cr3t"}, false},
		{"secret inside an object", map[string]any{"db": map[string]any{"host": "h", "password": "pw"}}, false},
		{"object without its secret", map[string]any{"db": map[string]any{"host": "h"}}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newChainFixture(t)
			row := f.tmpl.byID[f.tpl]
			row.ExtraVarsSchema = json.RawMessage(`{"fields":[{"name":"region","type":"string"},{"name":"token","type":"secret"},` +
				`{"name":"db","type":"object","fields":[{"name":"host","type":"string"},{"name":"password","type":"secret"}]}]}`)
			f.tmpl.byID[f.tpl] = row
			out, err := f.svc.EnqueueRunWith(ctx, f.org, f.tpl, jobs.RunRequest{Trigger: jobs.TriggerSchedule, TriggerRef: &ref,
				Overrides: &jobs.RunOverrides{ExtraVars: maps.Clone(c.vars), KeepForRetry: true}})
			if err != nil {
				t.Fatal(err)
			}
			if got := out[0].KeepOverrides; got != c.want {
				t.Fatalf("keep overrides = %v, want %v", got, c.want)
			}
		})
	}
}

// keptJob stores a finished run of f's template that failed on h1 and
// kept ov sealed until until.
func keptJob(t *testing.T, f chainFixture, trigger string, ov jobs.RunOverrides, until *time.Time) uuid.UUID {
	t.Helper()
	id := id7()
	raw, err := json.Marshal(ov)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := fakeSealer{}.SealAAD(raw, jobs.JobAAD(f.org, id))
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(base64.StdEncoding.EncodeToString(sealed))
	ref := id7()
	f.store.jobs[id] = storedJob{j: jobs.Job{
		ID: id, OrgID: f.org, Kind: jobs.KindRun, Status: jobs.StatusFailed, Trigger: trigger, TriggerRef: &ref,
		TemplateID: &f.tpl, HostIDs: []uuid.UUID{f.h1, f.h2}, RunGroupID: id7(), KeepOverrides: true, OverridesKeptUntil: until,
		Stats: map[string]any{jobs.StatsFailedHosts: []any{f.h1.String()}}, Payload: payload,
	}, payload: payload}
	return id
}

// TestKeptOverrides is backlog 2.55 R1/R6: a failed run's kept overrides
// come back with their untrusted marks and source, marked to be kept
// again, without the dry-run options; an older payload without a source
// is judged by the run's trigger.
func TestKeptOverrides(t *testing.T) {
	f := newChainFixture(t)
	until := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC) // the fixture's clock is 2026-09-14
	limit := "db*"
	id := keptJob(t, f, jobs.TriggerWebhook, jobs.RunOverrides{Limit: &limit, ExtraVars: map[string]any{"branch": "main", "n": json.Number("12345678901234567890")},
		Untrusted: true, UntrustedSource: jobs.UntrustedFromWebhook}, &until)
	got, err := f.svc.KeptOverrides(ctx, f.org, id)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Limit == nil || *got.Limit != "db*" || got.ExtraVars["branch"] != "main" || !got.Untrusted ||
		got.UntrustedSource != jobs.UntrustedFromWebhook || !got.KeepForRetry || got.Check || got.Diff {
		t.Fatalf("kept = %+v", got)
	}
	if n, ok := got.ExtraVars["n"].(json.Number); !ok || n.String() != "12345678901234567890" {
		t.Fatalf("a big number must stay exact: %#v", got.ExtraVars["n"])
	}

	old := keptJob(t, f, jobs.TriggerSchedule, jobs.RunOverrides{ExtraVars: map[string]any{"x": "y"}, UntrustedVars: true}, &until)
	got, err = f.svc.KeptOverrides(ctx, f.org, old)
	if err != nil || got == nil || got.UntrustedSource != jobs.UntrustedFromScheduleRequest {
		t.Fatalf("source from the trigger: %+v, %v", got, err)
	}

	trusted := keptJob(t, f, jobs.TriggerSchedule, jobs.RunOverrides{ExtraVars: map[string]any{"x": "y"}}, &until)
	got, err = f.svc.KeptOverrides(ctx, f.org, trusted)
	if err != nil || got == nil || got.UntrustedSource != "" || got.Untrusted || got.UntrustedVars {
		t.Fatalf("a person's values stay trusted: %+v, %v", got, err)
	}
}

// TestKeptOverridesExpired is backlog 2.55 R1/R8: nothing comes back past
// the kept time (whether or not the sweep ran yet), without a kept time,
// or for a job that is not a failed run.
func TestKeptOverridesExpired(t *testing.T) {
	f := newChainFixture(t)
	ov := jobs.RunOverrides{ExtraVars: map[string]any{"x": "y"}}
	past := time.Date(2026, 9, 14, 11, 59, 0, 0, time.UTC)
	for name, id := range map[string]uuid.UUID{
		"past its time": keptJob(t, f, jobs.TriggerSchedule, ov, &past),
		"no kept time":  keptJob(t, f, jobs.TriggerSchedule, ov, nil),
	} {
		got, err := f.svc.KeptOverrides(ctx, f.org, id)
		if err != nil || got != nil {
			t.Fatalf("%s: kept = %+v, %v; want none", name, got, err)
		}
	}
	if got, err := f.svc.KeptOverrides(ctx, f.org, id7()); err == nil || got != nil {
		t.Fatalf("unknown job: %+v, %v; want its error", got, err)
	}
}

// TestRetryFailedIntoKeepsAndGatesOnTheKeptLimit is backlog 2.55 R2/R6:
// a retry repeating kept values marks its own jobs to keep them again, and
// gates its zones on the kept limit, which replaced the template's in the
// run it retries.
func TestRetryFailedIntoKeepsAndGatesOnTheKeptLimit(t *testing.T) {
	f := newChainFixture(t)
	row := f.tmpl.byID[f.tpl]
	row.Limit = "web*"
	f.tmpl.byID[f.tpl] = row
	until := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	limit := "db*"
	id := keptJob(t, f, jobs.TriggerWebhook, jobs.RunOverrides{Limit: &limit, ExtraVars: map[string]any{"branch": "main"},
		Untrusted: true, UntrustedSource: jobs.UntrustedFromWebhook}, &until)
	kept, err := f.svc.KeptOverrides(ctx, f.org, id)
	if err != nil {
		t.Fatal(err)
	}
	out, err := f.svc.RetryFailedWith(ctx, f.org, id, nil, kept, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.res.limits[len(f.res.limits)-1]; got != "db*" {
		t.Fatalf("retry gated on %q, want the kept limit", got)
	}
	if !out[0].KeepOverrides || out[0].Trigger != jobs.TriggerManual {
		t.Fatalf("retry job = %+v, want a manual run keeping its values", out[0])
	}
	// Fix round 1 F4, F8: the retry keeps them no longer than the run it
	// retries, and they still come from that run's webhook trigger.
	stored := f.store.jobs[out[0].ID].j
	if stored.OverridesKeptCap == nil || !stored.OverridesKeptCap.Equal(until) {
		t.Fatalf("retry's cap = %v, want the retried run's kept time %v", stored.OverridesKeptCap, until)
	}
	if orig := f.store.jobs[id].j; stored.OverridesSourceRef == nil || *stored.OverridesSourceRef != *orig.TriggerRef {
		t.Fatalf("retry's source = %v, want the webhook trigger %v", stored.OverridesSourceRef, orig.TriggerRef)
	}
	sealed := openOverrides(t, f, out[0])
	if sealed.Limit == nil || *sealed.Limit != "db*" || sealed.ExtraVars["branch"] != "main" || !sealed.Untrusted || sealed.UntrustedSource != jobs.UntrustedFromWebhook {
		t.Fatalf("retry's sealed overrides = %+v", sealed)
	}

	// Its dry run keeps nothing: a dry run is never retried.
	dry := *kept
	dry.Check = true
	out, err = f.svc.RetryFailedWith(ctx, f.org, id, nil, &dry, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out[0].KeepOverrides {
		t.Fatal("a dry run of the retry must keep nothing")
	}
	if got := openOverrides(t, f, out[0]); got.ExtraVars["branch"] != "main" || got.UntrustedSource != jobs.UntrustedFromWebhook {
		t.Fatalf("dry run's sealed overrides = %+v", got)
	}
}
