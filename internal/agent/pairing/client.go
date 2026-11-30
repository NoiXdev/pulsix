package pairing

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/noixdev/pulsix/internal/enrolltoken"
)

// The pairing calls' failures the page tells apart.
var (
	// ErrRefused: the manager refused the code (unknown, used, expired,
	// or the link is no longer open); 3.137b answers all of them alike.
	ErrRefused = errors.New("the manager refused this connection")
	// ErrMismatch: the manager's answer does not match the link, so it
	// is not the manager the link names.
	ErrMismatch = errors.New("the manager's answer does not match the link")
	// ErrBusy: the manager's rate limit, or too many open requests here.
	ErrBusy = errors.New("too many attempts; try again in a minute")
	// ErrUnreachable: no answer from the manager.
	ErrUnreachable = errors.New("the manager could not be reached")
)

// Info is what the confirmation shows (the preview's answer, 3.137b R4).
type Info struct {
	DisplayName    string
	ManagerHost    string
	AgentAddress   string
	CAFingerprint  string
	ServerName     string
	ProbingAllowed bool
	ExpiresAt      time.Time
}

// Exchanged is the exchange's answer: the preview plus the token.
type Exchanged struct {
	Info
	Token string
}

// Client makes the two pairing calls and checks every answer against the
// link (plan R6, R7).
type Client struct {
	hc *http.Client
}

// Call limits.
const (
	callTimeout = 10 * time.Second
	maxAnswer   = 16 << 10
	// maxDisplayName is the display name's length on the page (3.137b
	// R10 allows 100).
	maxDisplayName = 100
)

// NewClient builds the client; nil uses one with a 10 s timeout. Redirects
// are never followed: the answer must come from the URL the link names.
func NewClient(hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: callTimeout}
	}
	c := *hc
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{hc: &c}
}

// wireInfo is the JSON both calls answer.
type wireInfo struct {
	DisplayName     string    `json:"display_name"`
	ManagerHost     string    `json:"manager_host"`
	AgentAddress    string    `json:"agent_address"`
	CAFingerprint   string    `json:"ca_fingerprint"`
	ServerName      string    `json:"server_name"`
	ProbingAllowed  bool      `json:"probing_allowed"`
	ExpiresAt       time.Time `json:"expires_at"`
	EnrollmentToken string    `json:"enrollment_token"`
}

// Preview reads the code without consuming it.
func (c *Client) Preview(ctx context.Context, l Link) (Info, error) {
	w, err := c.call(ctx, l, "/rollout/v1/pairing/preview")
	if err != nil {
		return Info{}, err
	}
	return check(l, w)
}

// Exchange consumes the code and returns the enrolment token, whose CA pin
// must be the link's.
func (c *Client) Exchange(ctx context.Context, l Link) (Exchanged, error) {
	w, err := c.call(ctx, l, "/rollout/v1/pairing/exchange")
	if err != nil {
		return Exchanged{}, err
	}
	info, err := check(l, w)
	if err != nil {
		return Exchanged{}, err
	}
	tok, err := enrolltoken.ParseAgent(w.EnrollmentToken)
	if err != nil {
		return Exchanged{}, fmt.Errorf("%w: no usable enrolment token", ErrMismatch)
	}
	if hex.EncodeToString(tok.CAPin[:]) != l.CAFingerprint {
		return Exchanged{}, fmt.Errorf("%w: the enrolment token names another CA", ErrMismatch)
	}
	return Exchanged{Info: info, Token: strings.TrimSpace(w.EnrollmentToken)}, nil
}

func (c *Client) call(ctx context.Context, l Link, path string) (wireInfo, error) {
	body, _ := json.Marshal(map[string]string{"code": l.Code})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.endpoint(path), bytes.NewReader(body))
	if err != nil {
		return wireInfo{}, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return wireInfo{}, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return wireInfo{}, ErrRefused
	case http.StatusTooManyRequests:
		return wireInfo{}, ErrBusy
	default:
		return wireInfo{}, fmt.Errorf("%w: answered %d", ErrUnreachable, resp.StatusCode)
	}
	var w wireInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAnswer)).Decode(&w); err != nil {
		return wireInfo{}, fmt.Errorf("%w: unreadable answer", ErrMismatch)
	}
	return w, nil
}

// check holds the answer against the link: the manager the link names
// answered, about the agent endpoint and CA the link names.
func check(l Link, w wireInfo) (Info, error) {
	switch {
	case canonicalHost(w.ManagerHost) != l.Host():
		return Info{}, fmt.Errorf("%w: it names another host", ErrMismatch)
	case w.AgentAddress != l.AgentAddr:
		return Info{}, fmt.Errorf("%w: it names another agent address", ErrMismatch)
	case !strings.EqualFold(w.CAFingerprint, l.CAFingerprint):
		return Info{}, fmt.Errorf("%w: it names another CA", ErrMismatch)
	case w.ServerName != "" && !validServerName(w.ServerName):
		return Info{}, fmt.Errorf("%w: malformed server name", ErrMismatch)
	}
	name := CleanDisplayName(w.DisplayName)
	if name == "" {
		return Info{}, fmt.Errorf("%w: no organization name", ErrMismatch)
	}
	return Info{
		DisplayName: name, ManagerHost: l.Host(), AgentAddress: l.AgentAddr, CAFingerprint: l.CAFingerprint,
		ServerName: w.ServerName, ProbingAllowed: w.ProbingAllowed, ExpiresAt: w.ExpiresAt,
	}, nil
}

// canonicalHost is a host[:port] the way Link.Host names it, "" when it is
// not a host.
func canonicalHost(hostport string) string {
	u, err := url.Parse("//" + hostport)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	host, err := asciiHost(u.Hostname())
	if err != nil {
		return ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if p := u.Port(); p != "" {
		return host + ":" + p
	}
	return host
}

// CleanDisplayName makes a manager-supplied name safe to put into a
// sentence: control, format (bidi overrides, isolates, zero-width), private
// and separator characters are dropped, white space collapsed, and the
// result cut to 100 characters. The page still renders it isolated.
func CleanDisplayName(s string) string {
	var b strings.Builder
	space := false
	n := 0
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			space = b.Len() > 0
			continue
		case unicode.In(r, unicode.Cc, unicode.Cf, unicode.Co, unicode.Cs, unicode.Zl, unicode.Zp) || r == unicode.ReplacementChar:
			continue
		}
		if n == maxDisplayName {
			break
		}
		if space {
			b.WriteByte(' ')
			space = false
			n++
			if n == maxDisplayName {
				break
			}
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}
