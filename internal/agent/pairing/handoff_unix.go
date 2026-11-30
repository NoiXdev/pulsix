//go:build !windows

package pairing

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"sync"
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

// answer turns a hand-off into the page URL to open: the paste form for
// no link, the request's confirmation for one.
func (s *Service) answer(ctx context.Context, link string) handoffAnswer {
	if !s.Active() {
		return handoffAnswer{Error: CodeEnrolled}
	}
	base := s.PageURL()
	if base == "" {
		return handoffAnswer{Error: CodeUnavailable}
	}
	if link == "" {
		return handoffAnswer{URL: base + "/pair"}
	}
	id, err := s.Submit(ctx, link)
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
	return handoffAnswer{URL: base + "/pair?r=" + url.QueryEscape(id)}
}

// DefaultHandoffSocket is where the agent listens for the URL handler
// while it awaits pairing (plan R3). /var/run is root's to write, so no
// one else can put a socket there first.
const DefaultHandoffSocket = "/var/run/pulsix-agent-pair.sock"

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
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	reply(h.svc.answer(ctx, req.Link))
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
	b, _ := json.Marshal(handoffRequest{Link: link})
	if _, err := conn.Write(append(b, '\n')); err != nil {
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
