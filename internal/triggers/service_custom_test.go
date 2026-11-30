package triggers_test

import (
	"errors"
	"testing"

	"github.com/noixdev/pulsix/internal/triggers"
)

// A custom trigger is created with its settings, header names stored
// canonical, and changed like any other; switching it to a fixed preset
// needs the custom settings gone (backlog 2.151).
func TestServiceCustomPreset(t *testing.T) {
	w := newWorld(t)
	in := w.templateInput()
	in.Preset, in.CustomAuth, in.CustomSignatureHeader, in.CustomSignaturePrefix, in.TimestampHeader =
		triggers.PresetCustom, triggers.AuthHMAC, "x-hub-signature-256", "sha256=", "x-hub-timestamp"
	c, err := w.svc.Create(ctx, w.org, w.actor, in)
	if err != nil {
		t.Fatal(err)
	}
	got, err := w.svc.Get(ctx, w.org, c.Trigger.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Auth() != triggers.AuthHMAC || got.SignatureHeader() != "X-Hub-Signature-256" || got.SignaturePrefix() != "sha256=" ||
		got.TimestampHeader != "X-Hub-Timestamp" {
		t.Fatalf("stored custom trigger = %s %s %q %s", got.Auth(), got.SignatureHeader(), got.SignaturePrefix(), got.TimestampHeader)
	}

	in.CustomAuth, in.CustomSignatureHeader, in.CustomSignaturePrefix, in.TimestampHeader = triggers.AuthToken, "authorization", "Bearer ", ""
	up, err := w.svc.Update(ctx, w.org, c.Trigger.ID, got.Revision, in)
	if err != nil {
		t.Fatal(err)
	}
	if up.Auth() != triggers.AuthToken || up.SignatureHeader() != "Authorization" || up.SignaturePrefix() != "Bearer " || up.TimestampHeader != "" {
		t.Fatalf("updated custom trigger = %+v", up)
	}

	in.Preset = triggers.PresetGitHub
	if _, err := w.svc.Update(ctx, w.org, c.Trigger.ID, up.Revision, in); !errors.Is(err, triggers.ErrInvalidInput) {
		t.Fatalf("github with custom settings = %v, want ErrInvalidInput", err)
	}
	in.CustomAuth, in.CustomSignatureHeader, in.CustomSignaturePrefix = "", "", ""
	gh, err := w.svc.Update(ctx, w.org, c.Trigger.ID, up.Revision, in)
	if err != nil || gh.Preset != triggers.PresetGitHub || gh.SignatureHeader() != "X-Hub-Signature-256" || gh.CustomAuth != "" {
		t.Fatalf("switch to github = %+v, %v", gh, err)
	}
}

func TestServiceCustomPresetRefusals(t *testing.T) {
	w := newWorld(t)
	for name, mut := range map[string]func(in *triggers.Input){
		"no auth":                   func(in *triggers.Input) { in.CustomAuth = "" },
		"no signature header":       func(in *triggers.Input) { in.CustomSignatureHeader = "" },
		"timestamp header on token": func(in *triggers.Input) { in.CustomAuth = triggers.AuthToken },
		"host":                      func(in *triggers.Input) { in.CustomSignatureHeader = "Host" },
		"same headers":              func(in *triggers.Input) { in.TimestampHeader = "X-Hub-Signature-256" },
	} {
		t.Run(name, func(t *testing.T) {
			in := w.templateInput()
			in.Preset, in.CustomAuth, in.CustomSignatureHeader, in.TimestampHeader = triggers.PresetCustom, triggers.AuthHMAC, "X-Hub-Signature-256", "X-Hub-Timestamp"
			mut(&in)
			if _, err := w.svc.Create(ctx, w.org, w.actor, in); !errors.Is(err, triggers.ErrInvalidInput) {
				t.Fatalf("Create = %v, want ErrInvalidInput", err)
			}
		})
	}
}
