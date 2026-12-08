package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/triggers"
)

// An update request carries every setting it names into the picture a
// person approves: a move to the custom preset with its signature, the
// mapping, the on-active rule and the rate limit.
func TestTriggerUpdateRequestCarriesEveryNamedSetting(t *testing.T) {
	f := newScheduleRequestFixture(t, "tr-patch")
	c := f.createTrigger(t, func(in *triggers.Input) { in.Name = "hook" })
	upd, _ := f.askTrigger(t, "/triggers/"+c.Trigger.ID.String()+"/update-requests", map[string]any{
		"preset": "custom", "auth": "hmac", "signature_header": "X-Release-Signature", "signature_prefix": "sha256=",
		"mapping":   map[string]any{"extra_vars": map[string]string{"release": "$.tag"}},
		"on_active": "skip", "rate_limit": map[string]any{"count": 7, "per": "1h"},
		"reason": "sign releases with our own header",
	}, http.StatusCreated)
	n := string(upd.Picture.Trigger.New)
	for _, want := range []string{`"preset":"custom"`, `"auth":"hmac"`, `"signature_header":"X-Release-Signature"`, `"signature_prefix":"sha256="`,
		`"release":"$.tag"`, `"on_active":"skip"`, `"count":7`, `"per":"1h"`} {
		if !strings.Contains(n, want) {
			t.Errorf("picture new = %s, want %s", n, want)
		}
	}
	if !strings.Contains(string(upd.Picture.Trigger.Current), `"name":"hook"`) {
		t.Fatalf("picture current = %s", upd.Picture.Trigger.Current)
	}
}

// A schedule update request may move the schedule to another template,
// set its mode and its guards; the picture shows them.
func TestScheduleUpdateRequestCarriesTemplateModeAndGuards(t *testing.T) {
	f := newScheduleRequestFixture(t, "sr-patch")
	resp := postJSON(t, f.adminC, f.schedulesURL(), f.scheduleBody("Nightly"))
	if resp.StatusCode != http.StatusCreated {
		t.Fatal(mustReadBody(t, resp))
	}
	var sched struct {
		Schedule struct {
			ID string `json:"id"`
		} `json:"schedule"`
	}
	decodeInto(t, resp, &sched)
	upd := f.ask(t, "/schedules/"+sched.Schedule.ID+"/update-requests", map[string]any{
		"template_id": f.templateID.String(), "mode": "cron", "cron": "15 5 * * *",
		"guards": map[string]any{"overlap": "queue", "maintenance": "skip"},
		"reason": "queue behind a running deploy",
	}, http.StatusCreated)
	n := string(upd.Picture.Schedule.New)
	for _, want := range []string{`"mode":"cron"`, `"cron":"15 5 * * *"`, `"overlap":"queue"`, `"maintenance":"skip"`, `"template_id":"` + f.templateID.String() + `"`} {
		if !strings.Contains(n, want) {
			t.Errorf("picture new = %s, want %s", n, want)
		}
	}
}
