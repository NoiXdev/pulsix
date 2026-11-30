package notify_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/notify"
)

// seedTrigger inserts a template-run webhook trigger for the world's
// schedule template.
func (w *outboxWorld) seedTrigger(t *testing.T, name string) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	if _, err := w.d.Pool().Exec(ctx, `INSERT INTO job_triggers (id, org_id, kind, template_id, name, preset, auth, signature_header, secret, rate_limit)
		VALUES ($1, $2, 'template_run', $3, $4, 'pulsix', 'hmac', 'X-Signature', '\x04', '{}')`, id, w.org, w.rootTemplate(t), name); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestTriggerAndTemplateRulesRoundTrip (backlog 2.72): a trigger's and a
// template's rules are stored merged per channel and read back per
// category; an unknown channel is invalid input and an empty set clears.
func TestTriggerAndTemplateRulesRoundTrip(t *testing.T) {
	w := newOutboxWorld(t, "run-rules-roundtrip")
	scoped := db.WithOrgScope(ctx, w.org)
	trigger, tmpl := w.seedTrigger(t, "deploy hook"), w.rootTemplate(t)
	rules := []notify.Rule{
		{On: notify.CategoryFailure, Channels: []uuid.UUID{w.chA.ID, w.chB.ID}},
		{On: notify.CategorySuccess, Channels: []uuid.UUID{w.chB.ID}},
	}
	views, err := w.svc.SetTriggerRules(scoped, w.org, trigger, rules)
	if err != nil || len(views) != 2 || views[0].On != notify.CategoryFailure || len(views[0].Channels) != 2 || views[1].On != notify.CategorySuccess {
		t.Fatalf("trigger rules = %+v, %v", views, err)
	}
	if views, err = w.svc.SetTemplateRules(scoped, w.org, tmpl, rules[1:]); err != nil || len(views) != 1 || views[0].Channels[0].ID != w.chB.ID {
		t.Fatalf("template rules = %+v, %v", views, err)
	}
	// The two owners do not see each other's rules, nor the schedule's.
	if views, err = w.svc.TemplateRules(scoped, w.org, tmpl); err != nil || len(views) != 1 {
		t.Fatalf("template read = %+v, %v", views, err)
	}
	unknown := []notify.Rule{{On: notify.CategoryFailure, Channels: []uuid.UUID{uuid.Must(uuid.NewV7())}}}
	if _, err := w.svc.SetTriggerRules(scoped, w.org, trigger, unknown); !errors.Is(err, notify.ErrInvalidInput) {
		t.Fatalf("trigger unknown channel = %v", err)
	}
	if _, err := w.svc.SetTemplateRules(scoped, w.org, tmpl, unknown); !errors.Is(err, notify.ErrInvalidInput) {
		t.Fatalf("template unknown channel = %v", err)
	}
	if views, err := w.svc.SetTriggerRules(scoped, w.org, trigger, nil); err != nil || len(views) != 0 {
		t.Fatalf("clearing = %+v, %v", views, err)
	}
}

// TestReplaceRulesOnADeletedOwner: a trigger or template deleted between
// the handler's read and the write is a missing owner, not the unknown
// channel the other foreign key reports.
func TestReplaceRulesOnADeletedOwner(t *testing.T) {
	w := newOutboxWorld(t, "run-rules-gone")
	scoped := db.WithOrgScope(ctx, w.org)
	rule := []notify.Rule{{On: notify.CategoryFailure, Channels: []uuid.UUID{w.chA.ID}}}
	if _, err := w.svc.SetTriggerRules(scoped, w.org, uuid.Must(uuid.NewV7()), rule); !errors.Is(err, notify.ErrNotFound) {
		t.Fatalf("a missing trigger = %v, want ErrNotFound", err)
	}
	if _, err := w.svc.SetTemplateRules(scoped, w.org, uuid.Must(uuid.NewV7()), rule); !errors.Is(err, notify.ErrNotFound) {
		t.Fatalf("a missing template = %v, want ErrNotFound", err)
	}
}
