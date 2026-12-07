package api_test

import (
	"net/http"
	"testing"
)

// TestTriggerListRefusesMalformedFilters: the list's template or
// repository filter must be an id.
func TestTriggerListRefusesMalformedFilters(t *testing.T) {
	f := newRunFixture(t, "trig-filters")
	for _, q := range []string{"?template_id=nope", "?repo_id=nope"} {
		if resp := requestJSON(t, f.viewerC, http.MethodGet, f.triggersURL()+q, nil); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s = %d: %s", q, resp.StatusCode, mustReadBody(t, resp))
		}
	}
}

// TestTriggerDisabledForReviewReadsAsSuch: a trigger an assistant's change
// disabled for review reads back disabled with its reason, both alone and
// in the list.
func TestTriggerDisabledForReviewReadsAsSuch(t *testing.T) {
	f := newRunFixture(t, "trig-review-read")
	resp := postJSON(t, f.operatorC, f.triggersURL(), map[string]any{
		"kind": "template_run", "template_id": f.templateID.String(), "name": "deploy on push", "preset": "github", "enabled": true,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatal(mustReadBody(t, resp))
	}
	var created triggerCreated
	decodeInto(t, resp, &created)
	if _, err := f.s.DB.Pool().Exec(t.Context(), `UPDATE job_triggers SET enabled = false, disabled_reason = 'assistant_change' WHERE id = $1`, created.Trigger.ID); err != nil {
		t.Fatal(err)
	}
	type trig struct {
		ID             string `json:"id"`
		Enabled        bool   `json:"enabled"`
		DisabledReason string `json:"disabled_reason"`
	}
	var one struct {
		Trigger trig `json:"trigger"`
	}
	decodeInto(t, requestJSON(t, f.viewerC, http.MethodGet, f.triggersURL()+"/"+created.Trigger.ID, nil), &one)
	if one.Trigger.Enabled || one.Trigger.DisabledReason != "assistant_change" {
		t.Fatalf("trigger = %+v, want disabled for review", one.Trigger)
	}
	var list struct {
		Triggers []trig `json:"triggers"`
	}
	decodeInto(t, requestJSON(t, f.viewerC, http.MethodGet, f.triggersURL()+"?template_id="+f.templateID.String(), nil), &list)
	if len(list.Triggers) != 1 || list.Triggers[0].DisabledReason != "assistant_change" {
		t.Fatalf("list = %+v", list.Triggers)
	}
}
