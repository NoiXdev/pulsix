package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pt "github.com/noixdev/pulsix/internal/agentdist/pkgcheck/pkgchecktest"
)

func write(t *testing.T, dir, name string, b []byte) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRun(t *testing.T) {
	dir := t.TempDir()
	const team = "5V8ZCK434F"
	scripts := pt.Scripts("arm", "intel")
	signed := write(t, dir, "signed.pkg", pt.Build(pt.Spec{Scripts: scripts, Cert: pt.Cert(t, "Developer ID Installer: X ("+team+")", team)}))
	unsigned := write(t, dir, "unsigned.pkg", pt.Build(pt.Spec{Scripts: scripts}))
	arm := write(t, dir, "pulsix-agent-darwin-arm64", []byte("arm"))
	intel := write(t, dir, "pulsix-agent-darwin-amd64", []byte("intel"))
	if err := os.MkdirAll(filepath.Join(dir, "o"), 0o755); err != nil {
		t.Fatal(err)
	}
	otherArm := write(t, filepath.Join(dir, "o"), "pulsix-agent-darwin-arm64", []byte("not arm"))
	for _, tc := range []struct {
		name string
		args []string
		code int
		out  string
	}{
		{"signed", []string{"-team", team, signed, arm, intel}, 0, "is signed by team"},
		{"signed required", []string{"-team", team, "-require-signed", signed, arm, intel}, 0, "is signed"},
		{"unsigned", []string{"-team", team, unsigned, arm, intel}, exitUnsigned, "not signed"},
		{"unsigned required", []string{"-team", team, "-require-signed", unsigned, arm, intel}, 1, "not signed"},
		{"other agent", []string{"-team", team, signed, otherArm, intel}, 1, "not the one built here"},
		{"other team", []string{"-team", "ABCDE12345", signed, arm, intel}, 1, "team"},
		{"missing file", []string{"-team", team, filepath.Join(dir, "nope"), arm}, 1, "nope"},
		{"missing agent file", []string{"-team", team, signed, filepath.Join(dir, "nope")}, 1, "nope"},
		{"no team", []string{signed, arm}, 2, "usage"},
		{"no agent", []string{"-team", team, signed}, 2, "usage"},
		{"bad flag", []string{"-bogus"}, 2, "usage"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			if code := run(tc.args, &out); code != tc.code {
				t.Fatalf("exit %d, want %d: %s", code, tc.code, out.String())
			}
			if !strings.Contains(out.String(), tc.out) {
				t.Errorf("output %q does not mention %q", out.String(), tc.out)
			}
		})
	}
}
