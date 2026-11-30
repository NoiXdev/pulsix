//go:build !windows

package rootpath

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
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

// TestCheckRefusesAFileChownedAway needs root: in a fresh root-owned 0700
// directory right under a root-only /, a file chowned to nobody is
// refused by its owner, the file branch of the rule on the real file
// system.
func TestCheckRefusesAFileChownedAway(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to chown")
	}
	if err := Check("/"); err != nil {
		t.Skipf("/ is not root-only here: %v", err)
	}
	dir, err := os.MkdirTemp("/", "pulsix-rootpath-test-")
	if err != nil {
		t.Skipf("cannot make a directory under /: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	p := filepath.Join(dir, "smartctl")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Check(p); err != nil {
		t.Fatalf("Check(%s) before the chown = %v, want it to pass", p, err)
	}
	if err := os.Chown(p, 65534, 65534); err != nil {
		t.Fatal(err)
	}
	err = Check(p)
	var u *UnsafeError
	if !errors.As(err, &u) || u.Path != p || u.Role != RoleFile || u.Reason != "owned by uid 65534, not by root" {
		t.Fatalf("Check(%s) = %v, want the file refused by its owner", p, err)
	}
}

func TestForProcess(t *testing.T) {
	g := ForProcess()
	if (os.Geteuid() == 0) != (g != nil) {
		t.Fatalf("ForProcess() = %v as euid %d", g != nil, os.Geteuid())
	}
}

// TestLookupError: a missing name, a name below a non-directory and a
// last name too long for any file system name nothing; a path too long
// as a whole, or one the agent may not read, could not be checked.
func TestLookupError(t *testing.T) {
	long := "/opt/" + strings.Repeat("a", nameMax+1)
	for _, tc := range []struct {
		p       string
		err     error
		missing bool
	}{
		{"/opt/x", fs.ErrNotExist, true},
		{"/opt/x", syscall.ENOTDIR, true},
		{"/opt/x", syscall.ENAMETOOLONG, false},
		{long, syscall.ENAMETOOLONG, true},
		{"/opt/x", fs.ErrPermission, false},
	} {
		got := lookupError(tc.p, &fs.PathError{Op: "lstat", Path: tc.p, Err: tc.err})
		if errors.Is(got, fs.ErrNotExist) != tc.missing || got == nil {
			t.Errorf("lookupError(%.20s…, %v) = %v, want missing %v", tc.p, tc.err, got, tc.missing)
		}
	}
}
