//go:build !windows

package pairing

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// maxHandoffLine bounds one hand-off message.
const maxHandoffLine = 4 << 10

type handoffRequest struct {
	Link string `json:"link"`
}

type handoffAnswer struct {
	URL   string `json:"url,omitempty"`
	Error string `json:"error,omitempty"`
}

// answer turns a hand-off into the page URL to open: a one-time secret
// (plan R18) the page exchanges for the session every pairing action
// needs, carrying the link, or none for the paste form. The manager is
// not contacted here: the preview waits for the page to be opened.
func (s *Service) answer(link string) handoffAnswer {
	if !s.Active() {
		return handoffAnswer{Error: CodeEnrolled}
	}
	base := s.PageURL()
	if base == "" {
		return handoffAnswer{Error: CodeUnavailable}
	}
	secret, err := s.Grant(link)
	switch {
	case errors.Is(err, ErrInvalidLink):
		return handoffAnswer{Error: CodeInvalidLink}
	case errors.Is(err, ErrEnrolled):
		return handoffAnswer{Error: CodeEnrolled}
	case errors.Is(err, ErrBusy):
		return handoffAnswer{Error: CodeBusy}
	case err != nil:
		s.opts.Log.Warn("a pairing hand-off failed", "err", err)
		return handoffAnswer{Error: CodeInternal}
	}
	return handoffAnswer{URL: base + "/pair?s=" + url.QueryEscape(secret)}
}

// DefaultHandoffSocket is where the agent listens for the URL handler
// while it awaits pairing (plan R3). /var/run itself is writable by group
// daemon on macOS, so the socket lives in a directory of its own that the
// agent creates root-owned and 0755 and checks before every bind (review
// finding 5).
const DefaultHandoffSocket = "/var/run/pulsix-agent/pair.sock"

// handoffTimeout bounds one hand-off: the preview inside takes at most
// callTimeout.
const handoffTimeout = callTimeout + 5*time.Second

// HandoffServer is the listening hand-off socket.
type HandoffServer struct {
	ln    *net.UnixListener
	svc   *Service
	allow func(uid uint32) bool
	wg    sync.WaitGroup
}

// ListenHandoff opens the hand-off socket at path, open to every local
// user (mode 0666), and serves it until Close. Each caller's uid comes
// from the socket itself; allow decides (ConsoleUserOrRoot in
// production). A socket left behind by an earlier run is replaced;
// anything else at path is refused.
func (s *Service) ListenHandoff(path string, allow func(uid uint32) bool) (*HandoffServer, error) {
	if err := privateDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	// Inside a directory only the agent's user can write, nothing can
	// swap the socket for a link between the checks below.
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s exists and is not a socket", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("remove the stale socket %s: %w", path, err)
		}
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("listen on %s: %w", path, err)
	}
	if fi, err := os.Lstat(path); err != nil || fi.Mode()&os.ModeSocket == 0 {
		_ = ln.Close()
		return nil, fmt.Errorf("%s is not the socket just made", path)
	}
	if err := os.Chmod(path, 0o666); err != nil { //nolint:gosec // every local user may ask; the peer's uid decides
		_ = ln.Close()
		return nil, fmt.Errorf("open %s to local users: %w", path, err)
	}
	h := &HandoffServer{ln: ln, svc: s, allow: allow}
	h.wg.Add(1)
	go h.serve()
	return h, nil
}

func (h *HandoffServer) serve() {
	defer h.wg.Done()
	for {
		conn, err := h.ln.AcceptUnix()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			h.svc.opts.Log.Warn("the pairing hand-off socket failed", "err", err)
			return
		}
		h.wg.Add(1)
		go func() {
			defer h.wg.Done()
			h.handle(conn)
		}()
	}
}

func (h *HandoffServer) handle(conn *net.UnixConn) {
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(handoffTimeout))
	reply := func(a handoffAnswer) {
		b, _ := json.Marshal(a)
		_, _ = conn.Write(append(b, '\n'))
	}
	uid, err := peerUID(conn)
	if err != nil || !h.allow(uid) {
		h.svc.opts.Log.Warn("a pairing hand-off from another user was refused", "uid", uid, "err", err)
		reply(handoffAnswer{Error: CodeForbidden})
		return
	}
	line, err := bufio.NewReaderSize(io.LimitReader(conn, maxHandoffLine), maxHandoffLine).ReadBytes('\n')
	var req handoffRequest
	if err != nil && !errors.Is(err, io.EOF) || json.Unmarshal(line, &req) != nil {
		reply(handoffAnswer{Error: CodeInvalidLink})
		return
	}
	reply(h.svc.answer(req.Link))
}

// privateDir makes sure dir is a real directory (no symlink) the agent's
// user owns, mode 0755: created when missing, its mode set through the
// opened directory (never through a path a link could redirect), and
// refused when it belongs to someone else or was swapped meanwhile.
func privateDir(dir string) error {
	if err := os.Mkdir(dir, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY, 0)
	if err != nil {
		return fmt.Errorf("%s is not a directory of its own: %w", dir, err)
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return fmt.Errorf("inspect %s: %w", dir, err)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || !fi.IsDir() || int(st.Uid) != os.Geteuid() {
		return fmt.Errorf("%s belongs to another user", dir)
	}
	if fi.Mode().Perm() != 0o755 {
		if err := f.Chmod(0o755); err != nil {
			return fmt.Errorf("protect %s: %w", dir, err)
		}
	}
	if lfi, err := os.Lstat(dir); err != nil || !os.SameFile(fi, lfi) {
		return fmt.Errorf("%s changed while it was checked", dir)
	}
	return nil
}

// Close stops the socket, removes it and waits for the hand-offs in
// flight.
func (h *HandoffServer) Close() {
	_ = h.ln.Close()
	h.wg.Wait()
}

// RequestPage hands a connect link (or "" for the paste form) to the agent
// over the socket at path and returns the page URL to open. A refusal is a
// *HandoffError; an agent that is not listening is CodeUnavailable.
func RequestPage(ctx context.Context, path, link string) (string, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return "", &HandoffError{Code: CodeUnavailable}
	}
	defer func() { _ = conn.Close() }()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	} else {
		_ = conn.SetDeadline(time.Now().Add(handoffTimeout))
	}
	return exchangeHandoff(conn, link)
}

// exchangeHandoff sends link over conn and turns the agent's answer into
// the page URL or a *HandoffError.
//
// A write that met a closed socket does not decide: the agent answers a
// caller it refuses without reading the request and closes
// (HandoffServer.handle), so a caller that writes only after that meets a
// closed socket (a broken pipe) while the refusal waits to be read
// (backlog 3.168). The answer decides; with none, the read fails and the
// agent is unavailable. Any other write failure is unavailable at once.
func exchangeHandoff(conn net.Conn, link string) (string, error) {
	b, _ := json.Marshal(handoffRequest{Link: link})
	if _, err := conn.Write(append(b, '\n')); err != nil && !peerClosed(err) {
		return "", &HandoffError{Code: CodeUnavailable}
	}
	line, err := bufio.NewReaderSize(io.LimitReader(conn, maxHandoffLine), maxHandoffLine).ReadBytes('\n')
	var a handoffAnswer
	if err != nil && !errors.Is(err, io.EOF) || json.Unmarshal(line, &a) != nil {
		return "", &HandoffError{Code: CodeUnavailable}
	}
	if a.Error != "" || a.URL == "" {
		code := a.Error
		if code == "" {
			code = CodeInternal
		}
		return "", &HandoffError{Code: code}
	}
	return a.URL, nil
}

// peerClosed reports a write that met the agent's side already closed: a
// broken pipe, "socket is not connected" (macOS) or a reset.
func peerClosed(err error) bool {
	return errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ENOTCONN) || errors.Is(err, syscall.ECONNRESET)
}
