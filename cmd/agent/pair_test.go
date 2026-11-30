//go:build !windows

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/agent/pairing"
)

type stubPairer struct{}

func (stubPairer) Preview(context.Context, pairing.Link) (pairing.Info, error) {
	return pairing.Info{DisplayName: "Acme"}, nil
}

func (stubPairer) Exchange(context.Context, pairing.Link) (pairing.Exchanged, error) {
	return pairing.Exchanged{}, pairing.ErrRefused
}

const pairLink = "pulsix-agent://enroll?v=1&url=https%3A%2F%2Fr.example&code=pxp1_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" +
	"&agent=a.example%3A8444&ca=abababababababababababababababababababababababababababababababab"

// TestRunPair: the subcommand prints the page to open, or the refusal's
// code for the URL-handler app (plan 3.137c R12).
func TestRunPair(t *testing.T) {
	dir, err := os.MkdirTemp("", "pxc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")

	var out bytes.Buffer
	if code := runPair(context.Background(), []string{"--stdin"}, strings.NewReader(pairLink+"\n"), &out, sock); code != 1 || out.String() != "error unavailable\n" {
		t.Fatalf("no agent = %d %q", code, out.String())
	}

	svc := pairing.New(stubPairer{}, pairing.Options{PageURL: func() string { return "http://127.0.0.1:8742" }})
	svc.SetActive(true)
	t.Cleanup(svc.Close)
	h, err := svc.ListenHandoff(sock, func(uint32) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)

	out.Reset()
	if code := runPair(context.Background(), []string{"--stdin"}, strings.NewReader(pairLink+"\n"), &out, sock); code != 0 || !strings.HasPrefix(out.String(), "open http://127.0.0.1:8742/pair?s=") {
		t.Fatalf("link = %d %q", code, out.String())
	}
	out.Reset()
	if code := runPair(context.Background(), nil, strings.NewReader(""), &out, sock); code != 0 || !strings.HasPrefix(out.String(), "open http://127.0.0.1:8742/pair?s=") {
		t.Fatalf("no link = %d %q", code, out.String())
	}
	out.Reset()
	if code := runPair(context.Background(), []string{"a", "b"}, strings.NewReader(""), &out, sock); code != 2 || out.String() != "error usage\n" {
		t.Fatalf("two args = %d %q", code, out.String())
	}
	svc.SetActive(false)
	out.Reset()
	if code := runPair(context.Background(), []string{"--stdin"}, strings.NewReader(pairLink+"\n"), &out, sock); code != 1 || out.String() != "error enrolled\n" {
		t.Fatalf("enrolled = %d %q", code, out.String())
	}
}

// TestRunPairingFlagWaits: --pairing without token or address does not
// stop on a missing manager address.
func TestRunPairingFlagLoads(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "agent.log")
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // shut down at once: only the configuration is under test
	code := runWithContext(ctx, []string{"--pairing", "--log-file", logPath}, []string{"PULSIX_DATA_DIR=" + dir, "PULSIX_AGENT_NAME=mac-1"})
	if code == 2 {
		t.Fatalf("--pairing refused the configuration:\n%s", readLog(t, logPath))
	}
	code = runWithContext(ctx, []string{"--log-file", logPath}, []string{"PULSIX_DATA_DIR=" + dir, "PULSIX_AGENT_NAME=mac-1"})
	if code != 2 {
		t.Fatalf("without --pairing = %d", code)
	}
}

// TestRunPairTakesNoLinkInArgv: the single-use code never rides in the
// command line, where any local user's ps shows it (re-review C): the
// link comes on stdin, and one in argv is refused before any hand-off.
func TestRunPairTakesNoLinkInArgv(t *testing.T) {
	var out bytes.Buffer
	if code := runPair(context.Background(), []string{pairLink}, strings.NewReader(""), &out, "/nonexistent/socket"); code != 2 ||
		!strings.Contains(out.String(), "error usage") {
		t.Fatalf("link in argv = %d %q", code, out.String())
	}
	out.Reset()
	long := strings.NewReader(strings.Repeat("x", 3*maxPairInput))
	if code := runPair(context.Background(), []string{"--stdin"}, long, &out, "/nonexistent/socket"); code != 1 ||
		!strings.Contains(out.String(), "error invalid_link") {
		t.Fatalf("oversized stdin = %d %q", code, out.String())
	}
	// The app passes it the same way.
	swift, err := os.ReadFile("../../deploy/agent/macos/helper/main.swift")
	if err != nil {
		t.Fatal(err)
	}
	src := string(swift)
	if !strings.Contains(src, `["pair", "--stdin"]`) || strings.Contains(src, `["pair", $0]`) || !strings.Contains(src, "standardInput") {
		t.Fatal("the URL-handler app does not hand the link over on stdin")
	}
}
