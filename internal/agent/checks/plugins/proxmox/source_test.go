//go:build !windows

package proxmox

import (
	"context"
	"errors"
	"os"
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
	src := execSource{pvesh: fakePvesh(t, `sleep 30 & echo $! > `+pidFile+`; wait`), timeout: 200 * time.Millisecond}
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
