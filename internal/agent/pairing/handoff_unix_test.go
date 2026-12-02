//go:build !windows

package pairing

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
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
