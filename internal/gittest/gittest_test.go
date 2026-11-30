package gittest_test

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/gittest"
)

// A global config that forces signing with a missing key must not reach the
// fixture's commit.
func TestEnvIgnoresForcedSigning(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git binary")
	}
	cfg := t.TempDir() + "/gitconfig"
	writeFile(t, cfg, "[commit]\n\tgpgsign = true\n[gpg]\n\tformat = ssh\n[user]\n\tsigningkey = /nonexistent\n")
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)

	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-b", "main"}, {"commit", "--allow-empty", "-m", "x"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = gittest.Env()
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
