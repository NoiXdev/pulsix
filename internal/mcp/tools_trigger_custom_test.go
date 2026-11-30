package mcp_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/tenancy"
	"github.com/noixdev/pulsix/internal/triggers"
)

// create_trigger and update_trigger carry the custom preset's settings
// (backlog 2.151): the picture shows them, the approval stores them, and a
// move to a fixed preset drops them.
func TestTriggerToolsCarryTheCustomPreset(t *testing.T) {
	f := newOrgFixture(t, tenancy.AreaAutomationRequest, tenancy.AreaTemplatesRead)
	cs := mustConnect(t, f.s, f.token)
	var req triggerRequestResult
	callOK(t, cs, "create_trigger", map[string]any{
		"kind": "template_run", "template_id": f.template.String(), "name": "hub ssh access", "preset": "custom",
		"auth": "hmac", "signature_header": "x-hub-signature-256", "signature_prefix": "sha256=", "timestamp_header": "x-hub-timestamp",
		"reason": "the hub signs its own way",
	}, &req)
	n := req.Picture.Trigger.New
	if n["preset"] != "custom" || n["auth"] != "hmac" || n["signature_header"] != "X-Hub-Signature-256" || n["signature_prefix"] != "sha256=" ||
		n["timestamp_header"] != "X-Hub-Timestamp" {
		t.Fatalf("create_trigger picture = %+v", n)
	}
	f.approveTrigger(t, req.RequestID)
	id := uuid.MustParse(req.Picture.Trigger.TriggerID)
	tr, err := f.s.Deps.Triggers.Get(f.scoped, f.org, id)
	if err != nil || tr.Preset != triggers.PresetCustom || tr.CustomAuth != triggers.AuthHMAC || tr.CustomSignatureHeader != "X-Hub-Signature-256" ||
		tr.CustomSignaturePrefix != "sha256=" || tr.TimestampHeader != "X-Hub-Timestamp" {
		t.Fatalf("approved trigger = %+v, %v", tr, err)
	}
	if out := callOK(t, cs, "get_trigger", map[string]any{"trigger_id": id.String()}, nil); !strings.Contains(out, `"signature_prefix":"sha256="`) {
		t.Fatalf("get_trigger = %s", out)
	}

	var upd triggerRequestResult
	callOK(t, cs, "update_trigger", map[string]any{"trigger_id": id.String(), "signature_prefix": "", "reason": "the hub dropped its prefix"}, &upd)
	if _, ok := upd.Picture.Trigger.New["signature_prefix"]; ok || upd.Picture.Trigger.New["auth"] != "hmac" {
		t.Fatalf("prefix removed pictured = %+v", upd.Picture.Trigger.New)
	}
	f.approveTrigger(t, upd.RequestID)
	if tr, _ := f.s.Deps.Triggers.Get(f.scoped, f.org, id); tr.CustomSignaturePrefix != "" || tr.CustomSignatureHeader != "X-Hub-Signature-256" {
		t.Fatalf("prefix removed = %+v", tr)
	}

	upd = triggerRequestResult{}
	callOK(t, cs, "update_trigger", map[string]any{"trigger_id": id.String(), "preset": "github", "reason": "moved to GitHub"}, &upd)
	f.approveTrigger(t, upd.RequestID)
	// The timestamp header the patch left out goes with the move as well
	// (fix round 1): GitHub takes none.
	if tr, _ := f.s.Deps.Triggers.Get(f.scoped, f.org, id); tr.Preset != triggers.PresetGitHub || tr.CustomAuth != "" || tr.CustomSignatureHeader != "" || tr.TimestampHeader != "" {
		t.Fatalf("moved to github = %+v", tr)
	}
}

// The tool descriptions name the custom preset and its settings.
func TestTriggerToolsDescribeTheCustomPreset(t *testing.T) {
	f := newOrgFixture(t, tenancy.AreaAutomationRequest, tenancy.AreaTemplatesRead)
	cs := mustConnect(t, f.s, f.token)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, tl := range res.Tools {
		if tl.Name != "create_trigger" && tl.Name != "update_trigger" {
			continue
		}
		seen++
		raw, err := json.Marshal(tl.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		var sch struct {
			Properties map[string]struct {
				Description string `json:"description"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(raw, &sch); err != nil {
			t.Fatal(err)
		}
		p := sch.Properties
		if !strings.Contains(p["preset"].Description, "custom") {
			t.Errorf("%s preset = %q", tl.Name, p["preset"].Description)
		}
		for _, field := range []string{"auth", "signature_header", "signature_prefix"} {
			if !strings.Contains(p[field].Description, "custom preset only") {
				t.Errorf("%s %s = %q", tl.Name, field, p[field].Description)
			}
		}
		if d := p["timestamp_header"].Description; strings.Contains(d, "pulsix preset only") || !strings.Contains(d, "custom") {
			t.Errorf("%s timestamp_header = %q", tl.Name, d)
		}
	}
	if seen != 2 {
		t.Fatalf("saw %d of the two trigger tools", seen)
	}
}
