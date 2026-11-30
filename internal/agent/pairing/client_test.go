package pairing

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/enrolltoken"
)

var bg = context.Background()

// testPin is the CA pin testCA names.
func testPin() [32]byte {
	var pin [32]byte
	b, _ := hex.DecodeString(testCA)
	copy(pin[:], b)
	return pin
}

func testToken(pin [32]byte) string {
	return enrolltoken.AgentString(enrolltoken.Token{ID: uuid.MustParse("00000000-0000-4000-8000-000000000009"), Secret: make([]byte, 32), CAPin: pin})
}

// fakeManager answers the two pairing calls; answer edits the JSON first.
type fakeManager struct {
	mu        sync.Mutex
	srv       *httptest.Server
	status    int
	answer    func(map[string]any)
	previews  int
	exchanges int
	codes     []string
}

func newFakeManager(t *testing.T) *fakeManager {
	t.Helper()
	m := &fakeManager{status: http.StatusOK}
	m.srv = httptest.NewServer(http.HandlerFunc(m.serve))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *fakeManager) serve(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var req struct{ Code string }
	_ = json.NewDecoder(r.Body).Decode(&req)
	m.codes = append(m.codes, req.Code)
	u, _ := url.Parse(m.srv.URL)
	body := map[string]any{
		"display_name": "Acme GmbH", "manager_host": u.Host, "agent_address": "agents.example:8444",
		"ca_fingerprint": testCA, "probing_allowed": false, "expires_at": "2026-11-30T12:10:00Z",
	}
	switch r.URL.Path {
	case "/rollout/v1/pairing/preview":
		m.previews++
	case "/rollout/v1/pairing/exchange":
		m.exchanges++
		body["enrollment_token"] = testToken(testPin())
		body["token_expires_at"] = "2026-11-30T12:15:00Z"
	default:
		http.NotFound(w, r)
		return
	}
	if m.answer != nil {
		m.answer(body)
	}
	if m.status != http.StatusOK {
		w.WriteHeader(m.status)
		_, _ = w.Write([]byte(`{"error":"pairing_refused"}`))
		return
	}
	_ = json.NewEncoder(w).Encode(body)
}

func (m *fakeManager) link(t *testing.T) Link {
	t.Helper()
	l, err := ParseLink(linkWith(m.srv.URL, testCode, "agents.example:8444", testCA))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestClientPreviewAndExchange(t *testing.T) {
	m := newFakeManager(t)
	m.answer = func(b map[string]any) { b["probing_allowed"] = true; b["server_name"] = "grpc.internal.example" }
	c := NewClient(nil)
	info, err := c.Preview(bg, m.link(t))
	if err != nil {
		t.Fatal(err)
	}
	if info.DisplayName != "Acme GmbH" || !info.ProbingAllowed || info.AgentAddress != "agents.example:8444" || info.ServerName != "grpc.internal.example" {
		t.Fatalf("info = %+v", info)
	}
	ex, err := c.Exchange(bg, m.link(t))
	if err != nil {
		t.Fatal(err)
	}
	if ex.Token != testToken(testPin()) || m.exchanges != 1 || m.codes[0] != testCode {
		t.Fatalf("exchange = %+v, %d, %v", ex, m.exchanges, m.codes)
	}
}

// TestClientRefusesMismatch: an answer that names another host, agent
// endpoint or CA is not from the manager the link names (plan R6, R7).
func TestClientRefusesMismatch(t *testing.T) {
	other := testPin()
	other[0] ^= 0xff
	for name, edit := range map[string]func(map[string]any){
		"host":         func(b map[string]any) { b["manager_host"] = "evil.example" },
		"agent":        func(b map[string]any) { b["agent_address"] = "evil.example:8444" },
		"ca":           func(b map[string]any) { b["ca_fingerprint"] = strings.Repeat("cd", 32) },
		"server name":  func(b map[string]any) { b["server_name"] = "bad name/x" },
		"no name":      func(b map[string]any) { b["display_name"] = "\u202e\u200b " },
		"token ca":     func(b map[string]any) { b["enrollment_token"] = testToken(other) },
		"token broken": func(b map[string]any) { b["enrollment_token"] = "pxa1.x" },
	} {
		t.Run(name, func(t *testing.T) {
			m := newFakeManager(t)
			m.answer = edit
			c := NewClient(nil)
			_, perr := c.Preview(bg, m.link(t))
			_, eerr := c.Exchange(bg, m.link(t))
			if !errors.Is(eerr, ErrMismatch) {
				t.Fatalf("exchange err = %v", eerr)
			}
			if !strings.HasPrefix(name, "token") && !errors.Is(perr, ErrMismatch) {
				t.Fatalf("preview err = %v", perr)
			}
		})
	}
}

func TestClientStatuses(t *testing.T) {
	for status, want := range map[int]error{
		http.StatusNotFound: ErrRefused, http.StatusTooManyRequests: ErrBusy,
		http.StatusInternalServerError: ErrUnreachable, http.StatusFound: ErrUnreachable,
	} {
		m := newFakeManager(t)
		m.status = status
		if _, err := NewClient(nil).Preview(bg, m.link(t)); !errors.Is(err, want) {
			t.Fatalf("status %d: err = %v, want %v", status, err, want)
		}
	}
	m := newFakeManager(t)
	m.srv.Close()
	if _, err := NewClient(nil).Preview(bg, m.link(t)); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("closed server: %v", err)
	}
}

func TestCleanDisplayName(t *testing.T) {
	for in, want := range map[string]string{
		"Acme GmbH":               "Acme GmbH",
		"  Acme \n\t GmbH ":       "Acme GmbH",
		"Acme\u202e HbmG\u202c":   "Acme HbmG",
		"A\u2066c\u2069me\u200b":  "Acme",
		"Acme\x00\x07":            "Acme",
		"Acme\u2028Corp":          "Acme Corp",
		strings.Repeat("x", 150):  strings.Repeat("x", 100),
		strings.Repeat("ab ", 60): strings.TrimSpace(strings.Repeat("ab ", 34))[:100],
		"Müller & Söhne <script>": "Müller & Söhne <script>",
		"�":                       "",
	} {
		if got := CleanDisplayName(in); got != want {
			t.Errorf("CleanDisplayName(%q) = %q, want %q", in, got, want)
		}
	}
}
