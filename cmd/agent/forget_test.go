package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/agent/pairing"
)

// TestPairForget: `pulsix-agent pair --forget` is root's, removes the
// pairing record of a device whose connection lapsed, and leaves a
// connected device alone (owner decision on R20, 2026-11-30).
func TestPairForget(t *testing.T) {
	dir := t.TempDir()
	env := []string{"PULSIX_DATA_DIR=" + dir}
	write := func() {
		t.Helper()
		if err := pairing.SaveRecord(dir, pairing.Record{ManagerAddr: "m.example:8444", DisplayName: "Old Corp"}); err != nil {
			t.Fatal(err)
		}
	}
	write()
	var out bytes.Buffer
	if code := runForget(env, 501, &out, func(string) bool { return false }); code != 1 || !strings.Contains(out.String(), "root") {
		t.Fatalf("as a user = %d %q", code, out.String())
	}
	if _, err := os.Stat(filepath.Join(dir, pairing.RecordFile)); err != nil {
		t.Fatal("a user's --forget removed the record")
	}
	out.Reset()
	if code := runForget(env, 0, &out, func(string) bool { return true }); code != 1 || !strings.Contains(out.String(), "connected") {
		t.Fatalf("connected device = %d %q", code, out.String())
	}
	out.Reset()
	if code := runForget(env, 0, &out, func(string) bool { return false }); code != 0 || !strings.Contains(out.String(), "Old Corp") {
		t.Fatalf("forget = %d %q", code, out.String())
	}
	if _, err := os.Stat(filepath.Join(dir, pairing.RecordFile)); !os.IsNotExist(err) {
		t.Fatalf("record still there: %v", err)
	}
	out.Reset()
	if code := runForget(env, 0, &out, func(string) bool { return false }); code != 0 || !strings.Contains(out.String(), "nothing") {
		t.Fatalf("forget twice = %d %q", code, out.String())
	}
}
