//go:build linux

package raid

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileSourceMissingIsNotExist(t *testing.T) {
	_, err := fileSource{path: filepath.Join(t.TempDir(), "nope")}.Read(context.Background())
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("err = %v", err)
	}
}

func TestFileSourceCapsRead(t *testing.T) {
	p := filepath.Join(t.TempDir(), "mdstat")
	if err := os.WriteFile(p, []byte(strings.Repeat("a", 2<<20)), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := fileSource{path: p}.Read(context.Background())
	if err != nil || len(b) != maxMdstatLen {
		t.Fatalf("len=%d err=%v", len(b), err)
	}
}

// TestFileSourceAnswers: the plugin reads /proc/mdstat, an ended check
// reads nothing, and a path that opens but does not read (a directory)
// names the file.
func TestFileSourceAnswers(t *testing.T) {
	if src, ok := newSource().(fileSource); !ok || src.path != "/proc/mdstat" {
		t.Fatalf("newSource() = %#v; want /proc/mdstat", newSource())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (fileSource{path: "/proc/mdstat"}).Read(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Read on an ended context = %v", err)
	}
	dir := t.TempDir()
	if _, err := (fileSource{path: dir}).Read(context.Background()); err == nil || !strings.HasPrefix(err.Error(), "read "+dir+": ") {
		t.Fatalf("Read of a directory = %v", err)
	}
}
