package runrequests_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/runrequests"
	"github.com/noixdev/pulsix/internal/triggers"
)

// customRun turns the world's template run trigger into the hub's custom
// trigger.
func (w *triggerWorld) customRun() {
	stored := w.trigs.byID[w.run]
	stored.Preset, stored.CustomAuth, stored.CustomSignatureHeader, stored.CustomSignaturePrefix, stored.TimestampHeader =
		triggers.PresetCustom, triggers.AuthHMAC, "X-Hub-Signature-256", "sha256=", "X-Hub-Timestamp"
	w.trigs.byID[w.run] = stored
}

// A create asks for a custom trigger: the request, its picture and what
// the approval creates carry the custom settings (backlog 2.151).
func TestTriggerRequestCreateCustom(t *testing.T) {
	w := newTriggerWorld()
	r := w.resolver()
	spec := w.runSpec()
	spec.Preset, spec.Auth, spec.SignatureHeader, spec.SignaturePrefix, spec.TimestampHeader =
		triggers.PresetCustom, triggers.AuthHMAC, "X-Hub-Signature-256", "sha256=", "X-Hub-Timestamp"
	ch, _, _, err := r.ValidateTrigger(context.Background(), id(), id(), runrequests.TriggerInput{Action: runrequests.TriggerCreate, Spec: spec})
	if err != nil {
		t.Fatal(err)
	}
	if s := ch.Spec; s.Auth != triggers.AuthHMAC || s.SignatureHeader != "X-Hub-Signature-256" || s.SignaturePrefix != "sha256=" {
		t.Fatalf("spec = %+v", s)
	}
	target := id()
	req := triggerRequest(triggers.KindTemplateRun, ch, target, w.x)
	p, err := r.Picture(context.Background(), id(), req)
	if err != nil {
		t.Fatal(err)
	}
	if n := p.Trigger.New; n.Preset != "custom" || n.Auth != "hmac" || n.SignatureHeader != "X-Hub-Signature-256" || n.SignaturePrefix != "sha256=" ||
		n.TimestampHeader != "X-Hub-Timestamp" {
		t.Fatalf("pictured = %+v", n)
	}
	if _, err := r.ApplyTrigger(context.Background(), id(), req, runrequests.PictureTrigger{Action: runrequests.TriggerCreate}, id()); err != nil {
		t.Fatal(err)
	}
	if c := w.trigs.created[0]; c.CustomAuth != triggers.AuthHMAC || c.CustomSignatureHeader != "X-Hub-Signature-256" || c.CustomSignaturePrefix != "sha256=" {
		t.Fatalf("created = %+v", c)
	}
}

// An update keeps the custom settings the patch leaves out and changes the
// ones it names; one that moves the trigger to a fixed preset drops them.
func TestTriggerRequestUpdateCustom(t *testing.T) {
	w := newTriggerWorld()
	w.customRun()
	r := w.resolver()
	prefix := "SHA256="
	ch, _, _, err := r.ValidateTrigger(context.Background(), id(), w.run, runrequests.TriggerInput{Action: runrequests.TriggerUpdate, TriggerID: w.run,
		Patch: &runrequests.TriggerPatch{SignaturePrefix: &prefix}})
	if err != nil {
		t.Fatal(err)
	}
	if s := ch.Spec; s.Preset != triggers.PresetCustom || s.Auth != triggers.AuthHMAC || s.SignatureHeader != "X-Hub-Signature-256" || s.SignaturePrefix != "SHA256=" ||
		s.TimestampHeader != "X-Hub-Timestamp" {
		t.Fatalf("spec = %+v", s)
	}
	req := triggerRequest(triggers.KindTemplateRun, ch, w.run, w.x)
	p, err := r.Picture(context.Background(), id(), req)
	if err != nil {
		t.Fatal(err)
	}
	if p.Trigger.Current.SignaturePrefix != "sha256=" || p.Trigger.New.SignaturePrefix != "SHA256=" || p.Trigger.Current.Auth != "hmac" {
		t.Fatalf("pictured current %+v, new %+v", p.Trigger.Current, p.Trigger.New)
	}

	github, empty := triggers.PresetGitHub, ""
	ch, _, _, err = r.ValidateTrigger(context.Background(), id(), w.run, runrequests.TriggerInput{Action: runrequests.TriggerUpdate, TriggerID: w.run,
		Patch: &runrequests.TriggerPatch{Preset: &github, TimestampHeader: &empty}})
	if err != nil {
		t.Fatal(err)
	}
	if s := ch.Spec; s.Preset != triggers.PresetGitHub || s.Auth != "" || s.SignatureHeader != "" || s.SignaturePrefix != "" {
		t.Fatalf("switched spec = %+v", s)
	}
	if v := w.trigs.validated[len(w.trigs.validated)-1]; v.CustomAuth != "" || v.CustomSignatureHeader != "" || v.CustomSignaturePrefix != "" {
		t.Fatalf("validated = %+v", v)
	}
	// Naming a custom setting together with a fixed preset reaches the
	// trigger service, which refuses it.
	auth := triggers.AuthToken
	if _, _, _, err = r.ValidateTrigger(context.Background(), id(), w.run, runrequests.TriggerInput{Action: runrequests.TriggerUpdate, TriggerID: w.run,
		Patch: &runrequests.TriggerPatch{Preset: &github, Auth: &auth}}); err != nil {
		t.Fatal(err)
	}
	if v := w.trigs.validated[len(w.trigs.validated)-1]; v.CustomAuth != triggers.AuthToken {
		t.Fatalf("validated = %+v", v)
	}
}

// A fixed preset's picture carries neither auth nor a prefix, so its
// canonical JSON (and the fingerprint of an open request) is what it was.
func TestTriggerPictureFixedPresetUnchanged(t *testing.T) {
	w := newTriggerWorld()
	r := w.resolver()
	name := "renamed"
	ch, _, _, err := r.ValidateTrigger(context.Background(), id(), w.run, runrequests.TriggerInput{Action: runrequests.TriggerUpdate, TriggerID: w.run, Patch: &runrequests.TriggerPatch{Name: &name}})
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.Picture(context.Background(), id(), triggerRequest(triggers.KindTemplateRun, ch, w.run, w.x))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*runrequests.TriggerState{p.Trigger.Current, p.Trigger.New} {
		b, _ := json.Marshal(s)
		if strings.Contains(string(b), `"auth"`) || strings.Contains(string(b), `"signature_prefix"`) || s.SignatureHeader != "X-Hub-Signature-256" {
			t.Fatalf("fixed preset state = %s", b)
		}
	}
	b, _ := json.Marshal(ch.Spec)
	if strings.Contains(string(b), `"auth"`) || strings.Contains(string(b), `"signature_header"`) || strings.Contains(string(b), `"signature_prefix"`) {
		t.Fatalf("fixed preset spec = %s", b)
	}
}

// A patch that moves a trigger to a preset that takes no timestamp header,
// or switches a custom trigger to token, clears a timestamp header it does
// not name; one it names explicitly reaches the trigger service, which
// refuses it (fix round 1).
func TestTriggerPatchClearsATimestampHeaderTheTargetCannotTake(t *testing.T) {
	github, bearer, pulsix := triggers.PresetGitHub, triggers.PresetBearer, triggers.PresetPulsix
	token := triggers.AuthToken
	explicit := "X-Hub-Timestamp"
	cases := []struct {
		name   string
		start  func(w *triggerWorld)
		patch  runrequests.TriggerPatch
		wantTS string
	}{
		{"custom to github", (*triggerWorld).customRun, runrequests.TriggerPatch{Preset: &github}, ""},
		{"custom hmac to token", (*triggerWorld).customRun, runrequests.TriggerPatch{Auth: &token}, ""},
		{"custom to pulsix keeps it", (*triggerWorld).customRun, runrequests.TriggerPatch{Preset: &pulsix}, "X-Hub-Timestamp"},
		{"pulsix to bearer", func(w *triggerWorld) {
			stored := w.trigs.byID[w.run]
			stored.Preset, stored.TimestampHeader = triggers.PresetPulsix, "X-Pulsix-Timestamp"
			w.trigs.byID[w.run] = stored
		}, runrequests.TriggerPatch{Preset: &bearer}, ""},
		{"explicit header stays for the service to refuse", (*triggerWorld).customRun, runrequests.TriggerPatch{Preset: &github, TimestampHeader: &explicit}, "X-Hub-Timestamp"},
		{"explicit header with token stays too", (*triggerWorld).customRun, runrequests.TriggerPatch{Auth: &token, TimestampHeader: &explicit}, "X-Hub-Timestamp"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newTriggerWorld()
			tc.start(w)
			r := w.resolver()
			if _, _, _, err := r.ValidateTrigger(context.Background(), id(), w.run, runrequests.TriggerInput{Action: runrequests.TriggerUpdate, TriggerID: w.run, Patch: &tc.patch}); err != nil {
				t.Fatal(err)
			}
			if v := w.trigs.validated[len(w.trigs.validated)-1]; v.TimestampHeader != tc.wantTS {
				t.Fatalf("validated timestamp header = %q, want %q", v.TimestampHeader, tc.wantTS)
			}
		})
	}
}
