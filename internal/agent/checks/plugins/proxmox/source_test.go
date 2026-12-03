//go:build !windows

package proxmox

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakePvesh writes a shell script standing in for pvesh.
func fakePvesh(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "pvesh")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPveshArgumentsAndOutput(t *testing.T) {
	src := execSource{pvesh: fakePvesh(t, `printf '%s|' "$@"`)}
	out, err := src.Get(context.Background(), "/nodes/pve1/storage/pbs/content", "--content", "backup")
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "get|/nodes/pve1/storage/pbs/content|--content|backup|--output-format|json|" {
		t.Fatalf("argv = %q", out)
	}
}

func TestPveshFailureCarriesStderr(t *testing.T) {
	src := execSource{pvesh: fakePvesh(t, `echo "no such resource" >&2; exit 2`)}
	_, err := src.Get(context.Background(), "/cluster/ceph/status")
	if err == nil || !strings.Contains(err.Error(), "no such resource") || !strings.Contains(err.Error(), "/cluster/ceph/status") {
		t.Fatalf("err = %v", err)
	}
}

func TestPveshTimeoutIsAnError(t *testing.T) {
	src := execSource{pvesh: fakePvesh(t, `exec sleep 5`), timeout: 100 * time.Millisecond}
	start := time.Now()
	_, err := src.Get(context.Background(), "/cluster/resources")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 4*time.Second {
		t.Fatal("the deadline did not stop pvesh")
	}
}

func TestReadFileBounded(t *testing.T) {
	p := filepath.Join(t.TempDir(), "big")
	if err := os.WriteFile(p, make([]byte, maxFile+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (execSource{}).ReadFile(p); err == nil {
		t.Fatal("an oversized file was read")
	}
}

// TestPveshTimeoutKillsItsChildren (fix round 1, M3): a child pvesh
// started (a backup client) dies with it at the deadline.
func TestPveshTimeoutKillsItsChildren(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	src := execSource{pvesh: fakePvesh(t, `sleep 30 & echo $! > `+pidFile+`; wait`), timeout: 2 * time.Second}
	if _, err := src.Get(context.Background(), "/nodes/pve1/storage/pbs/content"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatal("the child outlived pvesh's deadline")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestGetRefusesAnUnsafePvesh: as root (a guard set) a pvesh that fails
// the guard is not run, and the error names it and why.
func TestGetRefusesAnUnsafePvesh(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ran")
	p := fakePvesh(t, `touch `+marker)
	src := execSource{pvesh: p, safe: func(string) error { return errors.New("/usr is owned by uid 501, not by root") }}
	_, err := src.Get(context.Background(), "/cluster/resources")
	want := "pvesh at " + p + " is not safe to run as root (/usr is owned by uid 501, not by root)"
	if err == nil || err.Error() != want {
		t.Fatalf("Get = %v; want %q", err, want)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the unsafe pvesh ran")
	}
	// A guard that passes runs it.
	src.safe = func(string) error { return nil }
	if _, err := src.Get(context.Background(), "/cluster/resources"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("the vetted pvesh did not run")
	}
}

// TestNodeNeedsTheClusterMarker: a host without /etc/pve/local is not a
// node, whatever pvesh path it is given.
func TestNodeNeedsTheClusterMarker(t *testing.T) {
	if _, err := os.Stat(nodeMarker); err == nil {
		t.Skip("this host is a Proxmox VE node")
	}
	if (execSource{pvesh: fakePvesh(t, `exit 0`)}).Node() {
		t.Fatal("a host without the cluster marker is a node")
	}
}

// TestPveshFailureWithoutStderrCarriesTheExit: a pvesh that fails
// silently is reported with its exit status.
func TestPveshFailureWithoutStderrCarriesTheExit(t *testing.T) {
	src := execSource{pvesh: fakePvesh(t, `exit 3`)}
	_, err := src.Get(context.Background(), "/cluster/resources")
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 3 || !strings.HasPrefix(err.Error(), "pvesh get /cluster/resources: ") {
		t.Fatalf("err = %v", err)
	}
}

// TestPveshOutputIsCapped: more than maxOutput bytes is refused, not
// truncated into JSON that happens to parse.
func TestPveshOutputIsCapped(t *testing.T) {
	src := execSource{pvesh: fakePvesh(t, `head -c `+strconv.Itoa(maxOutput+1)+` /dev/zero`)}
	_, err := src.Get(context.Background(), "/cluster/resources")
	if !errors.Is(err, errOutputTooLarge) || !strings.HasPrefix(err.Error(), "pvesh get /cluster/resources: ") {
		t.Fatalf("err = %v", err)
	}
}

func TestCappedWriterKeepsTheFirstBytes(t *testing.T) {
	w := &cappedWriter{max: 4}
	for _, p := range []string{"ab", "cde", "fg"} {
		if n, err := w.Write([]byte(p)); n != len(p) || err != nil {
			t.Fatalf("Write(%q) = %d, %v", p, n, err)
		}
	}
	if string(w.buf) != "abcd" || !w.overflow {
		t.Fatalf("buf = %q, overflow = %v", w.buf, w.overflow)
	}
}

func TestReadFileAnswers(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "user.cfg")
	if err := os.WriteFile(p, []byte("user:root@pam"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := (execSource{}).ReadFile(p); err != nil || string(b) != "user:root@pam" {
		t.Fatalf("ReadFile = %q, %v", b, err)
	}
	if _, err := (execSource{}).ReadFile(filepath.Join(dir, "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing file err = %v", err)
	}
	// A directory opens but does not read.
	if _, err := (execSource{}).ReadFile(dir); err == nil {
		t.Fatal("a directory was read as a file")
	}
}
