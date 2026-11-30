package runrequests_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/inventory/schema"
	"github.com/noixdev/pulsix/internal/jobs"
	"github.com/noixdev/pulsix/internal/runrequests"
	"github.com/noixdev/pulsix/internal/templates"
)

// fakeKept is the queue's answer to what a failed run kept for its retry.
type fakeKept struct {
	ov    *jobs.RunOverrides
	err   error
	asked []uuid.UUID
	ended []uuid.UUID // jobs whose kept values were ended
}

func (f *fakeKept) KeptOverrides(_ context.Context, _, jobID uuid.UUID) (*jobs.RunOverrides, error) {
	f.asked = append(f.asked, jobID)
	return f.ov, f.err
}

func (f *fakeKept) EndKeptOverrides(_ context.Context, _, jobID uuid.UUID) error {
	f.ended = append(f.ended, jobID)
	return nil
}

func (w *world) keptResolver(kept *fakeKept) *runrequests.Resolver {
	return runrequests.NewResolver(runrequests.Sources{
		Templates: w.tmpls, Playbooks: w.pbs, Repos: w.repos, Jobs: w.jobs, Hosts: w.hosts, SSH: w.ssh,
		Credentials: w.creds, Vars: w.inv, VarsKey: w.key, Settings: w.settings, FollowUpRuns: w.rows, Overrides: w.ovr,
		Commits: w.commits, SyncJobs: w.syncs, RepoSyncs: w.repoSyncs,
		InventorySecrets: w.invSecrets, PlaybookVars: w.pbVars, Agents: w.agents, KeptOverrides: kept,
	})
}

// TestKeptRetryOverrides is backlog 2.55 R6/R7: a webhook run's kept
// values come back for its retry checked again as a webhook's (secrets
// refused, plain host patterns, the secret-shadow check on the failed
// hosts); a person's schedule values are checked as a person's (no
// shadow check); a run that kept nothing has nothing.
func TestKeptRetryOverrides(t *testing.T) {
	ctx, org, job := context.Background(), id(), id()
	w := newWorld()
	limit := "db*"
	kept := &fakeKept{ov: &jobs.RunOverrides{Limit: &limit, ExtraVars: map[string]any{"version": "1.2"}, Untrusted: true,
		UntrustedSource: jobs.UntrustedFromWebhook, KeepForRetry: true}}
	got, err := w.keptResolver(kept).KeptRetryOverrides(ctx, org, job)
	if err != nil || got != kept.ov {
		t.Fatalf("KeptRetryOverrides = %+v, %v; want the kept values", got, err)
	}
	if len(w.ovr.opts) != 1 || !w.ovr.opts[0].RefuseSecrets || !w.ovr.opts[0].StrictLimit ||
		w.ovr.calls[0].Limit == nil || *w.ovr.calls[0].Limit != "db*" || w.ovr.calls[0].ExtraVars["version"] != "1.2" {
		t.Fatalf("override check = %+v %+v, want a webhook's", w.ovr.calls, w.ovr.opts)
	}
	if len(w.invSecrets.asked) != 1 || !slices.Equal(w.invSecrets.asked[0], w.jobs.failed) {
		t.Fatalf("inventory asked about %v, want the failed hosts %v", w.invSecrets.asked, w.jobs.failed)
	}

	w = newWorld()
	kept = &fakeKept{ov: &jobs.RunOverrides{ExtraVars: map[string]any{"version": "1.2"}, KeepForRetry: true}}
	if got, err := w.keptResolver(kept).KeptRetryOverrides(ctx, org, job); err != nil || got != kept.ov {
		t.Fatalf("a person's values = %+v, %v", got, err)
	}
	if w.ovr.opts[0].RefuseSecrets || w.ovr.opts[0].StrictLimit || len(w.invSecrets.asked) != 0 {
		t.Fatalf("a person's values were checked as untrusted: %+v, asked %v", w.ovr.opts, w.invSecrets.asked)
	}

	for name, src := range map[string]*fakeKept{"none kept": {}, "no source": nil} {
		w := newWorld()
		res := w.resolver()
		if src != nil {
			res = w.keptResolver(src)
		}
		if got, err := res.KeptRetryOverrides(ctx, org, job); err != nil || got != nil {
			t.Fatalf("%s: %+v, %v", name, got, err)
		}
	}
}

// TestKeptRetryOverridesRefusals is backlog 2.55 R7 (Review Focus 5): a
// kept untrusted value that now shadows a secret of a failed host, or
// that the template's checks refuse (a field that became secret), refuses
// the retry instead of running with the template's values.
func TestKeptRetryOverridesRefusals(t *testing.T) {
	ctx, org, job := context.Background(), id(), id()
	webhook := func() *fakeKept {
		return &fakeKept{ov: &jobs.RunOverrides{ExtraVars: map[string]any{"version": "1.2"}, Untrusted: true,
			UntrustedSource: jobs.UntrustedFromWebhook, KeepForRetry: true}}
	}
	w := newWorld()
	w.invSecrets.names["version"] = true
	shadowed := webhook()
	if _, err := w.keptResolver(shadowed).KeptRetryOverrides(ctx, org, job); !errors.Is(err, runrequests.ErrInvalidInput) {
		t.Fatalf("over an inventory secret: %v, want ErrInvalidInput", err)
	}
	if len(shadowed.ended) != 0 {
		t.Fatalf("a shadow refusal ended the kept values: %v", shadowed.ended)
	}
	w = newWorld()
	w.ovr.err = errors.New("extra_vars.version: secret fields cannot be set from a webhook payload")
	if _, err := w.keptResolver(webhook()).KeptRetryOverrides(ctx, org, job); !errors.Is(err, runrequests.ErrInvalidInput) {
		t.Fatalf("refused by the template: %v, want ErrInvalidInput", err)
	}
	w = newWorld()
	w.ovr.err = templates.ErrNotFound
	if _, err := w.keptResolver(webhook()).KeptRetryOverrides(ctx, org, job); !errors.Is(err, runrequests.ErrNotFound) {
		t.Fatalf("template gone: %v, want ErrNotFound", err)
	}
}

// TestRetryOverridesFallsBackToKeptValues is backlog 2.55 R9: a run an
// approved request started repeats the request's extra vars; any other
// run repeats what it kept, and a kept value no longer allowed refuses the
// retry naming what it kept, never a value.
func TestRetryOverridesFallsBackToKeptValues(t *testing.T) {
	ctx := context.Background()
	w := newWiring()
	job := uuid.Must(uuid.NewV7())
	w.val.group = uuid.Must(uuid.NewV7()) // no request started the run
	w.val.kept = &jobs.RunOverrides{ExtraVars: map[string]any{"branch": "main"}, Untrusted: true, UntrustedSource: jobs.UntrustedFromWebhook, KeepForRetry: true}
	ov, err := w.svc.RetryOverrides(ctx, w.org, job)
	if err != nil || ov != w.val.kept {
		t.Fatalf("RetryOverrides = %+v, %v; want the kept values", ov, err)
	}

	w.val.keptErr = fmt.Errorf("%w: extra var branch: no longer allowed", runrequests.ErrInvalidInput)
	_, err = w.svc.RetryOverrides(ctx, w.org, job)
	var refusal *runrequests.RetryVarsError
	if !errors.As(err, &refusal) || !errors.Is(err, runrequests.ErrInvalidInput) || !strings.Contains(err.Error(), "kept") || strings.Contains(err.Error(), "main") ||
		!strings.HasSuffix(err.Error(), "; to run with the template's own values, start the template directly") {
		t.Fatalf("refusal = %v", err)
	}

	// A request's own values win; nothing kept is asked for then.
	g := uuid.Must(uuid.NewV7())
	w.store.rows[g] = runrequests.Request{ID: g, OrgID: w.org, Kind: runrequests.KindRun, Status: runrequests.StatusApproved, RunGroupID: &g,
		Overrides: &runrequests.Overrides{ExtraVars: map[string]any{"version": "1.2"}}}
	w.val.group, w.val.keptErr, w.val.keptCalls = g, nil, 0
	ov, err = w.svc.RetryOverrides(ctx, w.org, job)
	if err != nil || ov == nil || ov.ExtraVars["version"] != "1.2" || w.val.keptCalls != 0 {
		t.Fatalf("request's values = %+v, %v (kept asked %d times)", ov, err, w.val.keptCalls)
	}
}

// TestKeptRetryOverridesRefuseAFieldNowSecret is fix round 1 F5: a kept
// value whose field the template has made secret since the run refuses
// the retry naming the variable, whatever its source — a person's
// schedule value too — and never echoes the value.
func TestKeptRetryOverridesRefuseAFieldNowSecret(t *testing.T) {
	ctx, org, job := context.Background(), id(), id()
	for name, ov := range map[string]*jobs.RunOverrides{
		"person's schedule": {ExtraVars: map[string]any{"version": "1.2-s3cret"}, KeepForRetry: true},
		"webhook":           {ExtraVars: map[string]any{"version": "1.2-s3cret"}, Untrusted: true, UntrustedSource: jobs.UntrustedFromWebhook, KeepForRetry: true},
	} {
		w := newWorld()
		tm := w.tmpls.fakeTemplates[w.x]
		tm.ExtraVarsSchema = &schema.Schema{Fields: []schema.Field{{Name: "tag", Type: schema.TypeString}, {Name: "version", Type: schema.TypeSecret}}}
		w.tmpls.fakeTemplates[w.x] = tm
		kept := &fakeKept{ov: ov}
		_, err := w.keptResolver(kept).KeptRetryOverrides(ctx, org, job)
		if !errors.Is(err, runrequests.ErrInvalidInput) || !strings.Contains(err.Error(), "version") || strings.Contains(err.Error(), "s3cret") {
			t.Fatalf("%s: %v, want ErrInvalidInput naming version", name, err)
		}
		// Fix round 2 N2: what may no longer be repeated is not kept either.
		if !slices.Equal(kept.ended, []uuid.UUID{job}) {
			t.Fatalf("%s: ended %v, want the retried job's kept values ended", name, kept.ended)
		}
	}
}
