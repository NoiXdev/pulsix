package api_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

type customTriggerDTO struct {
	ID              string `json:"id"`
	Preset          string `json:"preset"`
	Auth            string `json:"auth"`
	SignatureHeader string `json:"signature_header"`
	SignaturePrefix string `json:"signature_prefix"`
	TimestampHeader string `json:"timestamp_header"`
	URL             string `json:"url"`
	Revision        int64  `json:"revision"`
}

// hubSign is the a3b hub's signature (owner brief 2026-11-30): lowercase
// hex HMAC-SHA256 of "<timestamp>.<raw body>" after "sha256=".
func hubSign(secret, ts string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(ts + "."))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

// A custom trigger created through the API accepts the hub's delivery
// exactly as the hub sends it, through the real hook route, and answers
// every variant the brief lists with the uniform 404 the other presets
// give (backlog 2.151).
func TestHookCustomPresetHub(t *testing.T) {
	f := newRunFixture(t, "hook-custom")
	resp := postJSON(t, f.operatorC, f.triggersURL(), map[string]any{
		"kind": "template_run", "template_id": f.templateID.String(), "name": "hub ssh access", "preset": "custom",
		"auth": "hmac", "signature_header": "x-hub-signature-256", "signature_prefix": "sha256=", "timestamp_header": "x-hub-timestamp",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatal(mustReadBody(t, resp))
	}
	var created struct {
		Trigger customTriggerDTO `json:"trigger"`
		Secret  string           `json:"secret"`
	}
	decodeInto(t, resp, &created)
	tr := created.Trigger
	if tr.Preset != "custom" || tr.Auth != "hmac" || tr.SignatureHeader != "X-Hub-Signature-256" || tr.SignaturePrefix != "sha256=" ||
		tr.TimestampHeader != "X-Hub-Timestamp" {
		t.Fatalf("created = %+v", tr)
	}
	var got struct {
		Trigger customTriggerDTO `json:"trigger"`
	}
	decodeInto(t, requestJSON(t, f.viewerC, http.MethodGet, f.triggersURL()+"/"+tr.ID, nil), &got)
	if got.Trigger.SignaturePrefix != "sha256=" || got.Trigger.Auth != "hmac" || got.Trigger.SignatureHeader != "X-Hub-Signature-256" {
		t.Fatalf("read back = %+v", got.Trigger)
	}

	body := []byte(`{"etag":"W/\"x\"","generatedAt":"2026-11-30T10:00:00.000Z"}`)
	now := strconv.FormatInt(time.Now().Unix(), 10)
	hub := func(ts, sig string) map[string]string {
		h := map[string]string{"X-Hub-Signature-256": sig}
		if ts != "" {
			h["X-Hub-Timestamp"] = ts
		}
		return h
	}
	if resp := hook(t, tr.URL, body, hub(now, hubSign(created.Secret, now, body))); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("hub delivery: %d %s", resp.StatusCode, mustReadBody(t, resp))
	}

	old := strconv.FormatInt(time.Now().Add(-10*time.Minute).Unix(), 10)
	bodyOnly := hmac.New(sha256.New, []byte(created.Secret))
	bodyOnly.Write(body)
	rejected := map[string]*http.Response{
		"bad signature":     hook(t, tr.URL, body, hub(now, "sha256=deadbeef")),
		"wrong secret":      hook(t, tr.URL, body, hub(now, hubSign("other", now, body))),
		"no prefix":         hook(t, tr.URL, body, hub(now, strings.TrimPrefix(hubSign(created.Secret, now, body), "sha256="))),
		"body-only MAC":     hook(t, tr.URL, body, hub(now, "sha256="+hex.EncodeToString(bodyOnly.Sum(nil)))),
		"no timestamp":      hook(t, tr.URL, body, hub("", hubSign(created.Secret, now, body))),
		"replayed":          hook(t, tr.URL, body, hub(old, hubSign(created.Secret, old, body))),
		"pulsix header":     hook(t, tr.URL, body, map[string]string{"X-Hub-Timestamp": now, "X-Pulsix-Signature-256": hubSign(created.Secret, now, body)}),
		"unknown trigger":   hook(t, f.s.HTTP.URL+"/api/v1/hooks/jobs/"+uuid.NewString(), body, hub(now, hubSign(created.Secret, now, body))),
		"github-style hook": hook(t, tr.URL, body, map[string]string{"X-Hub-Signature-256": "sha256=" + hex.EncodeToString(bodyOnly.Sum(nil))}),
	}
	uniform := ""
	for name, resp := range rejected {
		b := mustReadBody(t, resp)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d %s, want 404", name, resp.StatusCode, b)
		}
		if uniform == "" {
			uniform = b
		} else if b != uniform {
			t.Errorf("%s answers %q, others %q", name, b, uniform)
		}
	}

	// The test call signs with the custom settings.
	var test struct {
		Outcome string `json:"outcome"`
	}
	decodeInto(t, postJSON(t, f.operatorC, f.triggersURL()+"/"+tr.ID+"/test", map[string]any{"payload": map[string]any{"etag": "x"}}), &test)
	if test.Outcome != "triggered" && test.Outcome != "skipped_active" {
		t.Fatalf("test call outcome = %q", test.Outcome)
	}

	// Update: change the custom settings; a fixed preset refuses them.
	up := map[string]any{"kind": "template_run", "template_id": f.templateID.String(), "name": "hub ssh access", "preset": "custom",
		"auth": "token", "signature_header": "Authorization", "signature_prefix": "Token "}
	resp = requestWithHeaders(t, f.operatorC, http.MethodPut, f.triggersURL()+"/"+tr.ID, up, map[string]string{"If-Match": `"` + strconv.FormatInt(got.Trigger.Revision, 10) + `"`})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update: %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	var updated struct {
		Trigger customTriggerDTO `json:"trigger"`
	}
	decodeInto(t, resp, &updated)
	if updated.Trigger.Auth != "token" || updated.Trigger.SignatureHeader != "Authorization" || updated.Trigger.SignaturePrefix != "Token " || updated.Trigger.TimestampHeader != "" {
		t.Fatalf("updated = %+v", updated.Trigger)
	}
	if resp := hook(t, tr.URL, nil, map[string]string{"Authorization": "Token " + created.Secret}); resp.StatusCode != http.StatusAccepted && resp.StatusCode != http.StatusOK {
		t.Fatalf("token delivery: %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	up["preset"] = "github"
	resp = requestWithHeaders(t, f.operatorC, http.MethodPut, f.triggersURL()+"/"+tr.ID, up, map[string]string{"If-Match": `"` + strconv.FormatInt(updated.Trigger.Revision, 10) + `"`})
	if b := mustReadBody(t, resp); resp.StatusCode != http.StatusBadRequest || !strings.Contains(b, "custom preset only") {
		t.Fatalf("github with custom settings: %d %s", resp.StatusCode, b)
	}
}

// A fixed preset's response carries its fixed prefix; the request body
// refuses the custom settings for it.
func TestTriggerFixedPresetPrefixAndRefusal(t *testing.T) {
	f := newRunFixture(t, "trig-fixed-prefix")
	resp := postJSON(t, f.operatorC, f.triggersURL(), map[string]any{
		"kind": "template_run", "template_id": f.templateID.String(), "name": "bearer hook", "preset": "bearer",
	})
	var created struct {
		Trigger customTriggerDTO `json:"trigger"`
	}
	decodeInto(t, resp, &created)
	if created.Trigger.SignaturePrefix != "Bearer " || created.Trigger.Auth != "token" || created.Trigger.SignatureHeader != "Authorization" {
		t.Fatalf("bearer = %+v", created.Trigger)
	}
	resp = postJSON(t, f.operatorC, f.triggersURL(), map[string]any{
		"kind": "template_run", "template_id": f.templateID.String(), "name": "pulsix hook", "preset": "pulsix", "signature_header": "X-Sig",
	})
	if b := mustReadBody(t, resp); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("pulsix with a signature header: %d %s", resp.StatusCode, b)
	}
}
