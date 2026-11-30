//go:build !windows

package rootpath

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCheckRealSystemShell: /bin/sh passes on a system whose base is
// root-owned (every supported Linux and macOS); a host where it is not
// skips.
func TestCheckRealSystemShell(t *testing.T) {
	sh, err := filepath.EvalSymlinks("/bin/sh")
	if err != nil {
		t.Skipf("resolve /bin/sh: %v", err)
	}
	for d := sh; ; d = filepath.Dir(d) {
		fi, err := os.Lstat(d)
		if err != nil {
			t.Skipf("stat %s: %v", d, err)
		}
		if uid, ok := ownerOf(fi); !ok || uid != 0 || fi.Mode().Perm()&0o022 != 0 {
			t.Skipf("%s is not root-only on this host", d)
		}
		if d == "/" {
			break
		}
	}
	if err := Check("/bin/sh"); err != nil {
		t.Fatalf("Check(/bin/sh) = %v", err)
	}
	if err := Check("/"); err != nil {
		t.Fatalf("Check(/) = %v", err)
	}
}

// TestCheckRefusesATempFile: a test's temporary directory belongs to the
// user running the tests, or as root lies below a world-writable /tmp,
// so a file there never passes.
func TestCheckRefusesATempFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "smartctl")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() == 0 {
		// As root the temp directory may be root-owned and closed:
		// make it group-writable so the rule has something to refuse.
		if err := os.Chmod(filepath.Dir(p), 0o775); err != nil {
			t.Fatal(err)
		}
	}
	err := Check(p)
	if !errors.Is(err, ErrUnsafe) {
		t.Fatalf("Check(%s) = %v, want a refusal", p, err)
	}
}

// TestCheckRefusesAFileChownedAway needs root: a root-owned directory
// holding a file chowned to nobody refuses the file by its owner.
func TestCheckRefusesAFileChownedAway(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to chown")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "smartctl")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(p, 65534, 65534); err != nil {
		t.Fatal(err)
	}
	err := Check(p)
	if !errors.Is(err, ErrUnsafe) {
		t.Fatalf("Check(%s) = %v, want a refusal", p, err)
	}
	// The first refusal may be a directory above (a world-writable /tmp);
	// when the temp tree is closed it is the file's owner.
	if strings.HasPrefix(err.Error(), p) && !strings.Contains(err.Error(), "owned by uid 65534") {
		t.Fatalf("Check(%s) = %v, want the owner named", p, err)
	}
}

func TestForProcess(t *testing.T) {
	g := ForProcess()
	if (os.Geteuid() == 0) != (g != nil) {
		t.Fatalf("ForProcess() = %v as euid %d", g != nil, os.Geteuid())
	}
}
