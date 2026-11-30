//go:build !windows

package rootpath

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// cleanBase is a directory whose ancestors all pass for this user (temp
// directories under /tmp do not: sticky and world-writable).
func cleanBase(t *testing.T) string {
	t.Helper()
	me := os.Getuid()
	for _, cand := range []string{os.TempDir(), os.Getenv("HOME")} {
		if cand == "" {
			continue
		}
		dir, err := os.MkdirTemp(cand, "rp")
		if err != nil {
			continue
		}
		_ = os.Chmod(dir, 0o755)
		dir, _ = filepath.EvalSymlinks(dir)
		if check(dir, me, true) == nil {
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			return dir
		}
		_ = os.RemoveAll(dir)
	}
	t.Skip("no directory with clean ancestors")
	return ""
}

// TestCheck mirrors scripts/root-path-test.sh for the Go port (re-review:
// existing Mac installs report a binary others can swap).
func TestCheck(t *testing.T) {
	me := os.Getuid()
	base := cleanBase(t)
	bin := filepath.Join(base, "bin", "agent")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := check(bin, me, false); err != nil {
		t.Fatalf("clean path: %v", err)
	}
	if me != 0 {
		if err := Check(bin); !errors.Is(err, ErrNotRootOnly) || !strings.Contains(err.Error(), "not root") {
			t.Fatalf("a path this user owns passed as root's: %v", err)
		}
	}
	for name, tc := range map[string]struct {
		path string
		prep func()
		undo func()
	}{
		"group-writable directory": {bin, func() { _ = os.Chmod(filepath.Dir(bin), 0o775) }, func() { _ = os.Chmod(filepath.Dir(bin), 0o755) }},
		"other-writable file":      {bin, func() { _ = os.Chmod(bin, 0o757) }, func() { _ = os.Chmod(bin, 0o755) }},
		"sticky world-writable":    {bin, func() { _ = os.Chmod(filepath.Dir(bin), 0o1777) }, func() { _ = os.Chmod(filepath.Dir(bin), 0o755) }},
		"symlinked binary":         {filepath.Join(base, "link"), func() { _ = os.Symlink(bin, filepath.Join(base, "link")) }, func() {}},
		"symlinked directory":      {filepath.Join(base, "dirlink", "agent"), func() { _ = os.Symlink(filepath.Dir(bin), filepath.Join(base, "dirlink")) }, func() {}},
		"missing":                  {filepath.Join(base, "nope"), func() {}, func() {}},
	} {
		t.Run(name, func(t *testing.T) {
			tc.prep()
			defer tc.undo()
			if err := check(tc.path, me, false); !errors.Is(err, ErrNotRootOnly) {
				t.Fatalf("check = %v, want ErrNotRootOnly", err)
			}
		})
	}
	if err := Check("/"); err == nil {
		t.Fatal("/ is a directory, not a binary")
	}
}
