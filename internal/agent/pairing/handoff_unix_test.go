//go:build !windows

package pairing

import (
	"bufio"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// shortSocket is a socket path short enough for macOS's 104-byte limit.
func shortSocket(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "pxh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "s")
}

func listen(t *testing.T, s *Service, allow func(uint32) bool) string {
	t.Helper()
	path := shortSocket(t)
	h, err := s.ListenHandoff(path, allow)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	return path
}

func handoffCode(err error) string {
	var he *HandoffError
	if errors.As(err, &he) {
		return he.Code
	}
	return ""
}

// TestHandoffOpensTheRequest: the hand-off answers a one-time secret, not
// a request, and contacts no manager; the page opening the secret makes
// the request and starts the preview (review findings 1 and 7).
func TestHandoffOpensTheRequest(t *testing.T) {
	p := &fakePairer{info: acmeInfo(false)}
	clock := &testClock{}
	s := New(p, Options{Now: clock.Now, PageURL: func() string { return "http://127.0.0.1:8742" }})
	s.SetActive(true)
	t.Cleanup(s.Close)
	path := listen(t, s, func(uint32) bool { return true })

	got, err := RequestPage(bg, path, goodLink)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(got)
	secret := u.Query().Get("s")
	if !strings.HasPrefix(got, "http://127.0.0.1:8742/pair?s=") || secret == "" {
		t.Fatalf("url = %q", got)
	}
	if pv, _ := p.count(); pv != 0 {
		t.Fatal("the hand-off contacted the manager before the page was opened")
	}
	session, _, err := s.Redeem(secret)
	id := s.SessionRequest(session)
	if err != nil || id == "" {
		t.Fatalf("Redeem = %q, %q, %v", session, id, err)
	}
	if v, ok := s.Get(session, id); !ok || (v.Status != StatusAsk && v.Status != StatusPreviewing) {
		t.Fatalf("request = %+v, %v", v, ok)
	}
	if _, _, err := s.Redeem(secret); !errors.Is(err, ErrNoSession) {
		t.Fatalf("a secret redeemed twice: %v", err)
	}
	got, err = RequestPage(bg, path, "")
	if err != nil || !strings.HasPrefix(got, "http://127.0.0.1:8742/pair?s=") {
		t.Fatalf("no link = %q, %v", got, err)
	}
	if _, err := RequestPage(bg, path, "nonsense"); handoffCode(err) != CodeInvalidLink {
		t.Fatalf("garbage = %v", err)
	}
	// Nothing confirmed: the hand-off only opens the question.
	if _, ex := p.count(); ex != 0 {
		t.Fatal("the hand-off exchanged")
	}
	s.SetActive(false)
	if _, err := RequestPage(bg, path, goodLink); handoffCode(err) != CodeEnrolled {
		t.Fatalf("enrolled = %v", err)
	}
}

// TestHandoffChecksPeer: the socket's own peer credentials decide; the
// policy sees this process's uid (plan R3), and a refused caller gets no
// secret and makes the agent contact nobody.
func TestHandoffChecksPeer(t *testing.T) {
	p := &fakePairer{info: acmeInfo(false)}
	s := New(p, Options{PageURL: func() string { return "http://127.0.0.1:8742" }})
	s.SetActive(true)
	t.Cleanup(s.Close)
	var mu sync.Mutex
	var seen []uint32
	path := listen(t, s, func(uid uint32) bool {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, uid)
		return false
	})
	if _, err := RequestPage(bg, path, goodLink); handoffCode(err) != CodeForbidden {
		t.Fatalf("refused peer = %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 1 || seen[0] != uint32(os.Getuid()) {
		t.Fatalf("policy saw %v, want [%d]", seen, os.Getuid())
	}
	s.mu.Lock()
	grants := len(s.grants)
	s.mu.Unlock()
	if pv, _ := p.count(); pv != 0 || grants != 0 {
		t.Fatalf("a refused hand-off left %d grants and %d previews", grants, pv)
	}
}

func TestHandoffUnavailable(t *testing.T) {
	if _, err := RequestPage(bg, shortSocket(t), goodLink); handoffCode(err) != CodeUnavailable {
		t.Fatalf("no agent = %v", err)
	}
	// No page served yet: nothing to open.
	s, _ := newTestService(t, &fakePairer{info: acmeInfo(false)})
	path := listen(t, s, func(uint32) bool { return true })
	if _, err := RequestPage(bg, path, goodLink); handoffCode(err) != CodeUnavailable {
		t.Fatalf("no page = %v", err)
	}
}

func TestListenHandoffReplacesOnlyASocket(t *testing.T) {
	s, _ := newTestService(t, &fakePairer{})
	path := shortSocket(t)
	h, err := s.ListenHandoff(path, func(uint32) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o666 {
		t.Fatalf("mode = %v, %v", fi, err)
	}
	h.Close()
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ListenHandoff(path, func(uint32) bool { return true }); err == nil {
		t.Fatal("replaced a regular file")
	}
}

func TestConsoleUserOrRoot(t *testing.T) {
	if !ConsoleUserOrRoot(0) {
		t.Fatal("root refused")
	}
	// A uid nobody has never owns the console, whether this system has
	// one or not.
	if ConsoleUserOrRoot(4294967000) {
		t.Fatal("a user that does not exist admitted")
	}
	owner, ok := ownerOf(consoleDevice)
	if !ok {
		t.Skip("no console device here")
	}
	if !ConsoleUserOrRoot(owner) {
		t.Fatal("the console's owner refused")
	}
	if owner != 0 && ConsoleUserOrRoot(owner+1) {
		t.Fatal("another user admitted")
	}
}

// TestOwnerOf runs everywhere, unlike the console half above, which
// skips where there is no /dev/console (a container): the file's coverage
// no longer depends on the machine (backlog 7.126).
func TestOwnerOf(t *testing.T) {
	f := filepath.Join(t.TempDir(), "owned")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	owner, ok := ownerOf(f)
	if !ok || owner != uint32(os.Getuid()) {
		t.Fatalf("ownerOf(own file) = %d, %v; want %d, true", owner, ok, os.Getuid())
	}
	if _, ok := ownerOf(filepath.Join(t.TempDir(), "missing")); ok {
		t.Fatal("ownerOf(missing file) reported an owner")
	}
}

// TestListenHandoffNeedsAPrivateDirectory: the socket lives in a directory
// the agent's user owns and only it can write, made 0755 when missing; a
// symlink is refused and a directory others could write is made 0755
// again, so nobody can swap the socket for a link between bind and chmod
// (review finding 5).
func TestListenHandoffNeedsAPrivateDirectory(t *testing.T) {
	s, _ := newTestService(t, &fakePairer{})
	base := filepath.Dir(shortSocket(t))
	allow := func(uint32) bool { return true }

	fresh := filepath.Join(base, "run")
	h, err := s.ListenHandoff(filepath.Join(fresh, "s"), allow)
	if err != nil {
		t.Fatal(err)
	}
	h.Close()
	if fi, err := os.Lstat(fresh); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o755 {
		t.Fatalf("directory = %v, %v", fi, err)
	}
	// Reused as it is.
	h, err = s.ListenHandoff(filepath.Join(fresh, "s"), allow)
	if err != nil {
		t.Fatal(err)
	}
	h.Close()

	open := filepath.Join(base, "open")
	if err := os.Mkdir(open, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o777); err != nil {
		t.Fatal(err)
	}
	h, err = s.ListenHandoff(filepath.Join(open, "s"), allow)
	if err != nil {
		t.Fatal(err)
	}
	h.Close()
	if fi, err := os.Lstat(open); err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("an open directory stayed open: %v, %v", fi, err)
	}

	link := filepath.Join(base, "link")
	if err := os.Symlink(fresh, link); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ListenHandoff(filepath.Join(link, "s"), allow); err == nil {
		t.Fatal("followed a symlinked directory")
	}

	// A symlink where the socket goes is not removed or followed.
	target := filepath.Join(base, "target")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(fresh, "s")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ListenHandoff(filepath.Join(fresh, "s"), allow); err == nil {
		t.Fatal("replaced a symlink")
	}
	if fi, err := os.Stat(target); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the link's target changed: %v, %v", fi, err)
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("no entropy") }

// TestHandoffAnswerRefusals: a full grant table (or rate) answers busy, a secret
// that cannot be made answers internal (and is logged), and each code
// reads as a refusal.
func TestHandoffAnswerRefusals(t *testing.T) {
	page := func() string { return "http://127.0.0.1:8742" }
	clock := &testClock{now: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)}
	s := New(&fakePairer{}, Options{Now: clock.Now, PageURL: page})
	s.SetActive(true)
	t.Cleanup(s.Close)
	for i := range min(grantsPerMinute, maxGrants) {
		if a := s.answer(""); a.URL == "" {
			t.Fatalf("grant %d = %+v", i, a)
		}
	}
	if a := s.answer(""); a.Error != CodeBusy || a.URL != "" {
		t.Fatalf("over the rate = %+v; want busy", a)
	}

	var logs strings.Builder
	broken := New(&fakePairer{}, Options{Now: clock.Now, PageURL: page, Rand: failingReader{}, Log: slog.New(slog.NewTextHandler(&logs, nil))})
	broken.SetActive(true)
	t.Cleanup(broken.Close)
	if a := broken.answer(""); a.Error != CodeInternal {
		t.Fatalf("no randomness = %+v; want internal", a)
	}
	if !strings.Contains(logs.String(), "a pairing hand-off failed") || !strings.Contains(logs.String(), "no entropy") {
		t.Fatalf("log = %q", logs.String())
	}
	if got := (&HandoffError{Code: CodeBusy}).Error(); got != "pairing hand-off refused: busy" {
		t.Fatalf("Error() = %q", got)
	}
}

// TestHandoffRefusesAnUnreadableRequest: a caller that sends something
// other than the JSON line is told the link is invalid.
func TestHandoffRefusesAnUnreadableRequest(t *testing.T) {
	s, _ := newTestService(t, &fakePairer{})
	path := listen(t, s, func(uint32) bool { return true })
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.Write([]byte("not json\n")); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(line)) != `{"error":"invalid_link"}` {
		t.Fatalf("answer = %q", line)
	}
}

// fakeAgent answers every hand-off on a socket with reply, raw.
func fakeAgent(t *testing.T, reply string) string {
	t.Helper()
	path := shortSocket(t)
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = bufio.NewReader(conn).ReadBytes('\n')
			_, _ = conn.Write([]byte(reply))
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() { _ = ln.Close(); <-done })
	return path
}

// TestRequestPageReadsTheAnswer: an answer that is not JSON reads as an
// agent that is not there, an empty one as an internal refusal, and a
// caller's deadline bounds the exchange.
func TestRequestPageReadsTheAnswer(t *testing.T) {
	tests := []struct {
		name, reply, wantCode, wantURL string
	}{
		{name: "garbage", reply: "<html>\n", wantCode: CodeUnavailable},
		{name: "empty answer", reply: "{}\n", wantCode: CodeInternal},
		{name: "refusal", reply: `{"error":"forbidden"}` + "\n", wantCode: CodeForbidden},
		{name: "url without newline", reply: `{"url":"http://127.0.0.1:8742/pair?s=x"}`, wantURL: "http://127.0.0.1:8742/pair?s=x"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(bg, 5*time.Second)
			defer cancel()
			got, err := RequestPage(ctx, fakeAgent(t, tc.reply), goodLink)
			if handoffCode(err) != tc.wantCode || got != tc.wantURL {
				t.Fatalf("RequestPage = %q, %v; want %q, code %q", got, err, tc.wantURL, tc.wantCode)
			}
		})
	}
}

// TestListenHandoffPathRefusals: a socket directory under a missing
// parent, one another user owns, and a socket path too long to bind are
// each refused with the reason.
func TestListenHandoffPathRefusals(t *testing.T) {
	s, _ := newTestService(t, &fakePairer{})
	allow := func(uint32) bool { return true }
	base := filepath.Dir(shortSocket(t))

	_, err := s.ListenHandoff(filepath.Join(base, "missing", "run", "s"), allow)
	if err == nil || !strings.HasPrefix(err.Error(), "create "+filepath.Join(base, "missing", "run")+": ") {
		t.Fatalf("missing parent = %v", err)
	}
	if os.Geteuid() != 0 {
		if _, err := s.ListenHandoff("/s", allow); err == nil || err.Error() != "/ belongs to another user" {
			t.Fatalf("root's directory = %v", err)
		}
	}
	long := filepath.Join(base, strings.Repeat("x", 120))
	if _, err := s.ListenHandoff(long, allow); err == nil || !strings.HasPrefix(err.Error(), "listen on "+long+": ") {
		t.Fatalf("long path = %v", err)
	}
}

// TestRequestPageReadsARefusalSentBeforeTheRequest: the agent refuses a
// caller without reading its request and closes, so under load the
// caller's write can meet a closed socket (a broken pipe); the refusal
// already sent still decides, not "unavailable" (backlog 3.168). An
// agent that closes without answering stays unavailable.
func TestRequestPageReadsARefusalSentBeforeTheRequest(t *testing.T) {
	path := shortSocket(t)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	exchange := func(answer string) error {
		t.Helper()
		conn, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		srv, err := ln.AcceptUnix()
		if err != nil {
			t.Fatal(err)
		}
		if answer != "" {
			if _, err := srv.Write([]byte(answer + "\n")); err != nil {
				t.Fatal(err)
			}
		}
		if err := srv.Close(); err != nil { // before the caller writes
			t.Fatal(err)
		}
		rec := &writeRecorder{Conn: conn}
		_, err = exchangeHandoff(rec, goodLink)
		// The pin holds only if the write really met the closed socket.
		if !peerClosed(rec.err) {
			t.Fatalf("the request's write = %v, want it to meet the closed socket", rec.err)
		}
		return err
	}
	if err := exchange(`{"error":"` + CodeForbidden + `"}`); handoffCode(err) != CodeForbidden {
		t.Fatalf("refused before the request = %v, want %s", err, CodeForbidden)
	}
	if err := exchange(""); handoffCode(err) != CodeUnavailable {
		t.Fatalf("closed without an answer = %v, want %s", err, CodeUnavailable)
	}
}

// writeRecorder keeps the error of the last write through it.
type writeRecorder struct {
	net.Conn
	err error
}

func (w *writeRecorder) Write(b []byte) (int, error) {
	n, err := w.Conn.Write(b)
	w.err = err
	return n, err
}

// TestRequestPageGivesUpOnAnotherWriteFailure: only a write that met the
// agent's closed socket waits for its answer; any other write failure is
// unavailable at once, not after the read's deadline.
func TestRequestPageGivesUpOnAnotherWriteFailure(t *testing.T) {
	path := shortSocket(t)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	srv, err := ln.AcceptUnix() // open, never answering
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()
	_ = conn.SetWriteDeadline(time.Now().Add(-time.Second))
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	start := time.Now()
	_, err = exchangeHandoff(conn, goodLink)
	if handoffCode(err) != CodeUnavailable || time.Since(start) > 2*time.Second {
		t.Fatalf("write past its deadline = %v after %v, want unavailable at once", err, time.Since(start))
	}
}

func TestPeerClosed(t *testing.T) {
	for _, err := range []error{syscall.EPIPE, syscall.ENOTCONN, syscall.ECONNRESET,
		&net.OpError{Op: "write", Err: os.NewSyscallError("write", syscall.EPIPE)}} {
		if !peerClosed(err) {
			t.Errorf("peerClosed(%v) = false", err)
		}
	}
	for _, err := range []error{nil, os.ErrDeadlineExceeded, net.ErrClosed, syscall.ENOBUFS} {
		if peerClosed(err) {
			t.Errorf("peerClosed(%v) = true", err)
		}
	}
}
