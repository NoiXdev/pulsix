package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/inventory/schema"
	"github.com/noixdev/pulsix/internal/jobs"
	"github.com/noixdev/pulsix/internal/templates"
)

// TestRetryFailedKeepsWebhookOverrides is backlog 2.55 (Review Focus 4,
// 6): a failed webhook run keeps its values for a week, which the job
// detail says without serving them; Retry failed, its retry and the
// retry's dry run each carry them, still judged as a webhook's (inert);
// a kept value the template no longer allows refuses the retry naming
// the variable, never the value.
func TestRetryFailedKeepsWebhookOverrides(t *testing.T) {
	f := newRunRequestFixture(t, "retry-kept-webhook")
	f.overridesTemplate(t)
	worker := uuid.Must(uuid.NewV7())
	if _, err := f.s.DB.Pool().Exec(context.Background(),
		`INSERT INTO workers (id, org_id, zone_id, name, cert_serial) VALUES ($1, $2, $3, $4, $5)`,
		worker, f.orgID, f.zoneA, "w-kept", "serial-"+worker.String()); err != nil {
		t.Fatal(err)
	}
	const value = "{{ lookup('pipe','id') }}"
	const inert = `{"__ansible_unsafe":"{{ lookup('pipe','id') }}"}`
	ref := seedWebhookTrigger(t, f)
	started, err := f.s.Deps.Jobs.EnqueueRunWith(f.scoped, f.orgID, f.templateID, jobs.RunRequest{
		Trigger: jobs.TriggerWebhook, TriggerRef: &ref,
		Overrides: &jobs.RunOverrides{ExtraVars: map[string]any{"version": value}, Untrusted: true, UntrustedSource: jobs.UntrustedFromWebhook, KeepForRetry: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	// claimAndFail claims zone A's next job, checks its version var and
	// fails it on host A; check is whether the job must be a dry run.
	claimAndFail := func(what string, check bool) string {
		t.Helper()
		claim, err := f.s.Queue.ClaimFor(context.Background(), worker, f.orgID, []uuid.UUID{f.zoneA}, "v1", jobs.ClaimCaps{SupportsCheckMode: true})
		if err != nil || claim == nil {
			t.Fatalf("%s: claim = %+v %v", what, claim, err)
		}
		if v := claim.Job.GetExtraVars()["version"]; v != inert || claim.Job.GetCheck() != check {
			t.Fatalf("%s: claimed version = %s check %v, want the webhook's value, inert, check %v", what, v, claim.Job.GetCheck(), check)
		}
		id := uuid.MustParse(claim.Job.GetId())
		if err := f.s.Queue.FinishFor(context.Background(), jobs.WorkerRef{ID: worker, OrgID: f.orgID, ZoneID: f.zoneA}, id, jobs.StatusFailed,
			map[string]any{jobs.StatsFailedHosts: []any{f.hostA.String()}, jobs.StatsUnreachableHosts: []any{}}, "playbook failed"); err != nil {
			t.Fatalf("%s: finish: %v", what, err)
		}
		return id.String()
	}
	var first string
	for _, j := range started {
		if j.ZoneID == f.zoneA {
			first = j.ID.String()
		}
	}
	if got := claimAndFail("the webhook run", false); got != first {
		t.Fatalf("claimed %s, want zone A's job %s", got, first)
	}

	// The detail says until when, and nothing about the values.
	resp, err := f.adminC.Get(f.baseURL() + "/" + first)
	if err != nil {
		t.Fatal(err)
	}
	body := mustReadBody(t, resp)
	var out struct {
		Job struct {
			FinishedAt         *time.Time `json:"finished_at"`
			OverridesKeptUntil *time.Time `json:"overrides_kept_until"`
		} `json:"job"`
	}
	err = json.Unmarshal([]byte(body), &out)
	detail := out.Job
	if err != nil || detail.OverridesKeptUntil == nil || detail.FinishedAt == nil {
		t.Fatalf("detail = %s %v", body, err)
	}
	if d := detail.OverridesKeptUntil.Sub(*detail.FinishedAt) - jobs.KeptOverridesFor; d < -time.Second || d > time.Second {
		t.Fatalf("kept until %v, want a week after %v", detail.OverridesKeptUntil, detail.FinishedAt)
	}
	if strings.Contains(body, "lookup") || strings.Contains(body, "version") {
		t.Fatalf("the detail serves the kept values: %s", body)
	}

	retry := postJSON(t, f.adminC, f.baseURL()+"/"+first+"/retry-failed", nil)
	if retry.StatusCode != http.StatusAccepted {
		t.Fatalf("retry = %d %s", retry.StatusCode, mustReadBody(t, retry))
	}
	second := claimAndFail("the retry", false)

	// A retry of the retry repeats them again, here as a dry run.
	dry := postJSON(t, f.adminC, f.baseURL()+"/"+second+"/retry-failed/dry-run", nil)
	if dry.StatusCode != http.StatusAccepted {
		t.Fatalf("dry run of the retry = %d %s", dry.StatusCode, mustReadBody(t, dry))
	}
	claimAndFail("the retry's dry run", true)

	// The template makes the variable secret: the kept value is refused.
	updateTemplate(t, f, func(in *templates.UpdateInput) {
		in.ExtraVarsSchema = &schema.Schema{Fields: []schema.Field{{Name: "version", Type: schema.TypeSecret}, {Name: "api_key", Type: schema.TypeSecret}}}
		in.ExtraVars = map[string]any{"version": "9.9", "api_key": "tmpl-s3cret-77aa"}
	})
	refused := postJSON(t, f.adminC, f.baseURL()+"/"+second+"/retry-failed", nil)
	text := mustReadBody(t, refused)
	if refused.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(text, "kept for its retry are no longer allowed") ||
		!strings.Contains(text, "to run with the template's own values, start the template directly") ||
		!strings.Contains(text, "version") || strings.Contains(text, "lookup") {
		t.Fatalf("retry of a value no longer allowed = %d %s", refused.StatusCode, text)
	}
	// Fix round 2 N2: a value for a field now secret is not kept either.
	ended, err := f.s.Deps.Jobs.Get(f.scoped, f.orgID, uuid.MustParse(second))
	if err != nil || len(ended.Payload) != 0 || ended.OverridesKeptUntil == nil || ended.OverridesKeptUntil.After(time.Now().Add(time.Minute)) {
		t.Fatalf("refused run = payload %d bytes, kept until %v, %v; want its kept values ended", len(ended.Payload), ended.OverridesKeptUntil, err)
	}
}

// seedWebhookTrigger stores a webhook trigger of f's template, the source
// kept values must still have when a retry reads them (fix round 2 N1).
func seedWebhookTrigger(t *testing.T, f runRequestFixture) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	if _, err := f.s.DB.Pool().Exec(context.Background(),
		`INSERT INTO job_triggers (id, org_id, kind, template_id, name, preset, auth, signature_header, secret, rate_limit)
		 VALUES ($1, $2, 'template_run', $3, $4, 'pulsix', 'hmac', 'X-Signature', '\x04', '{}')`,
		id, f.orgID, f.templateID, "hook-"+id.String()); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestRetryFailedWithoutKeptValuesUsesTheTemplates is backlog 2.55 R3/R8:
// a webhook run whose kept time has passed, and a schedule run that set a
// secret-typed field, retry with the template's own values; the detail
// shows no kept time for the second.
func TestRetryFailedWithoutKeptValuesUsesTheTemplates(t *testing.T) {
	f := newRunRequestFixture(t, "retry-kept-none")
	f.overridesTemplate(t)
	ref := seedWebhookTrigger(t, f)
	cases := []struct {
		name string
		req  jobs.RunRequest
		age  bool // move the kept time into the past
	}{
		{"past its time", jobs.RunRequest{Trigger: jobs.TriggerWebhook, TriggerRef: &ref,
			Overrides: &jobs.RunOverrides{ExtraVars: map[string]any{"version": "2.0"}, Untrusted: true, UntrustedSource: jobs.UntrustedFromWebhook, KeepForRetry: true}}, true},
		{"secret field", jobs.RunRequest{Trigger: jobs.TriggerSchedule, TriggerRef: &ref,
			Overrides: &jobs.RunOverrides{ExtraVars: map[string]any{"version": "2.0", "api_key": "sched-s3cret"}, KeepForRetry: true}}, false},
	}
	for _, c := range cases {
		started, err := f.s.Deps.Jobs.EnqueueRunWith(f.scoped, f.orgID, f.templateID, c.req)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		var job jobs.Job
		for _, j := range started {
			if j.ZoneID == f.zoneA {
				job = j
			}
		}
		finishJob(t, f.s, f.zoneA, job.ID, jobs.StatusFailed, map[string]any{
			jobs.StatsFailedHosts: []any{f.hostA.String()}, jobs.StatsUnreachableHosts: []any{},
		}, "playbook failed")
		if c.age {
			if _, err := f.s.DB.Pool().Exec(context.Background(), `UPDATE jobs SET overrides_kept_until = now() - interval '1 minute' WHERE id = $1`, job.ID); err != nil {
				t.Fatal(err)
			}
		} else if got, _ := f.s.Deps.Jobs.Get(f.scoped, f.orgID, job.ID); got.OverridesKeptUntil != nil {
			t.Fatalf("%s: kept until %v, want nothing kept", c.name, got.OverridesKeptUntil)
		}
		resp := postJSON(t, f.adminC, f.baseURL()+"/"+job.ID.String()+"/retry-failed", nil)
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("%s: retry = %d %s", c.name, resp.StatusCode, mustReadBody(t, resp))
		}
		var out struct {
			Jobs []jobDTO `json:"jobs"`
		}
		decodeInto(t, resp, &out)
		got, err := f.s.Deps.Jobs.Get(f.scoped, f.orgID, mustUUID(t, out.Jobs[0].ID))
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Payload) != 0 || got.KeepOverrides {
			t.Fatalf("%s: retry carries overrides (%d bytes, keep %v), want the template's values", c.name, len(got.Payload), got.KeepOverrides)
		}
		// Out of zone A's queue, so the next case claims its own run.
		if err := f.s.Deps.Jobs.Cancel(f.scoped, f.orgID, got.ID); err != nil {
			t.Fatal(err)
		}
	}
}
