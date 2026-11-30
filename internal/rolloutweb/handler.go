// Package rolloutweb is the public face of rollout links (backlog 3.137b,
// plan docs/superpowers/plans/2026-11-30-rollout-links-3.137b.md): the
// rollout page a link opens, the connect page its "Connect this device"
// leads to, the two pairing calls the agent makes, and the placeholder
// downloads. Nothing else is reachable through this handler (plan R6): it
// is what PULSIX_ROLLOUT_LISTEN serves, and what the main listener mounts
// under /rollout/ when that listener is not set.
//
// Everything here is anonymous, so every refusal looks the same (plan R4,
// R9), every response carries strict headers, and every address is rate
// limited (plan R7).
package rolloutweb

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/clientip"
	"github.com/noixdev/pulsix/internal/logredact"
	"github.com/noixdev/pulsix/internal/rollout"
)

// Service is the slice of rollout.Service the routes use.
type Service interface {
	Page(ctx context.Context, token string) (rollout.Page, error)
	StartPairing(ctx context.Context, token string) (rollout.Connect, error)
	Preview(ctx context.Context, code string) (rollout.PairingInfo, error)
	Exchange(ctx context.Context, code string) (rollout.Exchanged, uuid.UUID, uuid.UUID, error)
}

// Auditor records a pairing exchange (the anonymous enrolment's first
// step) as a system event.
type Auditor interface {
	RecordPairing(ctx context.Context, orgID, linkID uuid.UUID, from netip.Addr)
}

// Installer is one signed installer package.
type Installer struct {
	// Name is the file name the download is saved under.
	Name string
	Open func() (fs.File, error)
}

// Installers looks up the signed installer for a system and architecture.
type Installers interface {
	Installer(goos, arch string) (Installer, bool)
}

// macArch is the one macOS package's architecture: it carries the agent
// for Apple silicon and Intel alike (3.137c R11).
const macArch = "universal"

// PairingPage is where an unenrolled agent takes a pasted connect string
// (3.137c R4): its loopback page, on the device itself.
const PairingPage = "http://127.0.0.1:8742/pair"

// Rate limits per client address (plan R7).
const (
	PageLimit   = 60
	StrictLimit = 10
	LimitWindow = time.Minute
	// maxBody bounds a pairing call's JSON body.
	maxBody = 4 << 10
)

// Deps wires the handler.
type Deps struct {
	Service Service
	Audit   Auditor
	// Installers are the signed installer packages the page offers
	// (plan 4); nil offers none, and Mac reads "not available yet" like
	// Windows. No unsigned file is ever offered to end users (the spec's
	// anti-goal, fix round 1 finding 2).
	Installers Installers
	// ClientIP resolves the client address through the trusted proxies.
	ClientIP *clientip.Resolver
	// Clock drives the rate limits; nil is time.Now.
	Clock func() time.Time
	Log   *slog.Logger
}

//go:embed assets
var assets embed.FS

var pages = template.Must(template.New("").ParseFS(assets, "assets/layout.html"))

// pageSet parses the layout with one body template.
func pageSet(body string) *template.Template {
	return template.Must(template.Must(pages.Clone()).ParseFS(assets, "assets/"+body))
}

var (
	invalidPage = pageSet("invalid.html")
	rolloutPage = pageSet("page.html")
	connectPage = pageSet("connect.html")
)

type handler struct {
	deps   Deps
	page   *clientip.Limiter
	strict *clientip.Limiter
	log    *slog.Logger
	script []byte
}

// New builds the handler. It answers every path outside its routes with a
// plain 404.
func New(deps Deps) http.Handler {
	if deps.Clock == nil {
		deps.Clock = time.Now
	}
	if deps.ClientIP == nil {
		deps.ClientIP = clientip.New(nil)
	}
	h := &handler{
		deps: deps, log: deps.Log,
		page:   clientip.NewLimiter(PageLimit, LimitWindow, deps.Clock),
		strict: clientip.NewLimiter(StrictLimit, LimitWindow, deps.Clock),
	}
	if h.log == nil {
		h.log = slog.Default()
	}
	h.script, _ = assets.ReadFile("assets/rollout.js")
	r := chi.NewRouter()
	r.Use(recoverer(h.log), headers, http.NewCrossOriginProtection().Handler)
	r.NotFound(plainNotFound)
	r.MethodNotAllowed(plainNotFound)
	r.Get("/rollout/l/{token}", h.limited(h.page, h.servePage))
	r.Post("/rollout/l/{token}/connect", h.limited(h.page, h.limited(h.strict, h.serveConnect)))
	r.Get("/rollout/assets/rollout.js", h.limited(h.page, h.serveScript))
	r.Get("/rollout/download/{os}/{arch}", h.limited(h.page, h.serveDownload))
	r.Post("/rollout/v1/pairing/preview", h.limited(h.strict, h.servePreview))
	r.Post("/rollout/v1/pairing/exchange", h.limited(h.strict, h.serveExchange))
	return r
}

// csp is the policy every response carries: this origin's one script,
// inline styles for the page's own stylesheet, nothing framed, no form
// posted elsewhere.
const csp = "default-src 'none'; script-src 'self'; style-src 'unsafe-inline'; img-src 'self'; " +
	"base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// headers sets the strict response headers. The link's URL carries its
// secret, so no page may leak it as a referrer, and no answer is cached.
func headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cache-Control", "no-store")
		h.Set("X-Robots-Tag", "noindex, nofollow")
		// The listener that terminates TLS itself pins it (fix round 1,
		// finding 8); behind a proxy the proxy speaks for the scheme.
		if r.TLS != nil {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

func recoverer(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if v := recover(); v != nil {
					// The path may carry a link token: log it redacted, as
					// the request log does (fix round 2, finding A).
					log.ErrorContext(r.Context(), "rollout route panicked", "panic", v, "path", logredact.Path(r.URL.Path))
					http.Error(w, "internal error", http.StatusInternalServerError)
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

func plainNotFound(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "404 page not found", http.StatusNotFound)
}

// limited spends one request of the address's budget in lim, answering
// 429 when it is gone: JSON on the pairing calls, a page elsewhere.
func (h *handler) limited(lim *clientip.Limiter, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ip := h.deps.ClientIP.FromRequest(r)
		if lim.Allow(ip) {
			next(w, r)
			return
		}
		remaining, _ := lim.Refused(ip)
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(remaining.Seconds())))))
		if strings.HasPrefix(r.URL.Path, "/rollout/v1/") {
			writeJSON(w, http.StatusTooManyRequests, apiError{Error: "rate_limited"})
			return
		}
		t := catalogue[pickLang(r.Header.Get("Accept-Language"))]
		h.render(w, r, http.StatusTooManyRequests, invalidPage, view{T: t, Title: t.TooManyTitle, Heading: t.TooManyTitle, Body: t.TooManyBody})
	}
}

// view is what the templates read.
type view struct {
	T           texts
	Title       string
	Heading     string
	Body        string
	System      string
	ConnectPath string
	PagePath    string
	AgentURL    string
	AgentHref   template.URL
	// Mac is whether the signed macOS package exists.
	Mac bool
	// PairingPage is the agent's loopback pairing page.
	PairingPage string
}

func (h *handler) render(w http.ResponseWriter, r *http.Request, status int, t *template.Template, v view) {
	var b strings.Builder
	if err := t.ExecuteTemplate(&b, "layout", v); err != nil {
		h.log.ErrorContext(r.Context(), "render rollout page", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, b.String())
}

// invalid is the one answer for every link that does not work (plan R9).
func (h *handler) invalid(w http.ResponseWriter, r *http.Request, t texts) {
	h.render(w, r, http.StatusNotFound, invalidPage, view{T: t, Title: t.InvalidTitle, Heading: t.InvalidTitle, Body: t.InvalidBody})
}

// failed answers an unexpected error: logged, and shown as the invalid
// page, so even a fault reveals nothing about the link.
func (h *handler) failed(w http.ResponseWriter, r *http.Request, t texts, err error) {
	if !errors.Is(err, rollout.ErrRefused) {
		h.log.ErrorContext(r.Context(), "rollout page", "err", err)
	}
	h.invalid(w, r, t)
}

func (h *handler) servePage(w http.ResponseWriter, r *http.Request) {
	t := catalogue[pickLang(r.Header.Get("Accept-Language"))]
	token := chi.URLParam(r, "token")
	p, err := h.deps.Service.Page(r.Context(), token)
	if err != nil {
		h.failed(w, r, t, err)
		return
	}
	heading := fmt.Sprintf(t.Title, p.DisplayName)
	h.render(w, r, http.StatusOK, rolloutPage, view{
		T: t, Title: heading, Heading: heading, System: systemOf(r.UserAgent()),
		ConnectPath: "/rollout/l/" + token + "/connect",
		Mac:         h.hasInstaller("darwin", macArch),
	})
}

func (h *handler) serveConnect(w http.ResponseWriter, r *http.Request) {
	t := catalogue[pickLang(r.Header.Get("Accept-Language"))]
	token := chi.URLParam(r, "token")
	c, err := h.deps.Service.StartPairing(r.Context(), token)
	if err != nil {
		h.failed(w, r, t, err)
		return
	}
	heading := fmt.Sprintf(t.ConnectTitle, c.DisplayName)
	h.render(w, r, http.StatusOK, connectPage, view{
		T: t, Title: heading, Heading: heading, PagePath: "/rollout/l/" + token,
		// The scheme is the agent's own; html/template would otherwise
		// refuse it as unsafe. Every value inside is query-escaped.
		AgentURL: c.AgentURL, AgentHref: template.URL(c.AgentURL), //nolint:gosec // built by rollout.AgentURL, escaped
		PairingPage: PairingPage,
	})
}

// systemOf guesses the visitor's system from the User-Agent: windows,
// macos or other.
func systemOf(ua string) string {
	switch {
	case strings.Contains(ua, "Windows"):
		return "windows"
	case strings.Contains(ua, "Macintosh"), strings.Contains(ua, "Mac OS X"):
		return "macos"
	}
	return "other"
}

func (h *handler) serveScript(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	_, _ = w.Write(h.script)
}

func (h *handler) hasInstaller(goos, arch string) bool {
	if h.deps.Installers == nil {
		return false
	}
	_, ok := h.deps.Installers.Installer(goos, arch)
	return ok
}

// serveDownload serves a signed installer package, and only one the
// Installers port knows (plan R8 as fix round 1 changed it); everything
// else is 404.
func (h *handler) serveDownload(w http.ResponseWriter, r *http.Request) {
	goos, arch := chi.URLParam(r, "os"), chi.URLParam(r, "arch")
	if goos != "darwin" || arch != macArch || h.deps.Installers == nil {
		plainNotFound(w, r)
		return
	}
	inst, ok := h.deps.Installers.Installer(goos, arch)
	if !ok {
		plainNotFound(w, r)
		return
	}
	f, err := inst.Open()
	if err != nil {
		h.log.ErrorContext(r.Context(), "open the rollout installer", "os", goos, "arch", arch, "err", err)
		plainNotFound(w, r)
		return
	}
	defer func() { _ = f.Close() }()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+inst.Name+`"`)
	if rs, ok := f.(io.ReadSeeker); ok {
		http.ServeContent(w, r, inst.Name, time.Time{}, rs)
		return
	}
	_, _ = io.Copy(w, f)
}

// pairingRequest is both pairing calls' body.
type pairingRequest struct {
	Code string `json:"code"`
}

// pairingInfo is the preview's answer and the first half of the
// exchange's (plan R4).
type pairingInfo struct {
	DisplayName    string    `json:"display_name"`
	ManagerHost    string    `json:"manager_host"`
	AgentAddress   string    `json:"agent_address"`
	CAFingerprint  string    `json:"ca_fingerprint"`
	ServerName     string    `json:"server_name,omitempty"`
	ProbingAllowed bool      `json:"probing_allowed"`
	ExpiresAt      time.Time `json:"expires_at"`
}

type exchanged struct {
	pairingInfo
	EnrollmentToken string    `json:"enrollment_token"`
	TokenExpiresAt  time.Time `json:"token_expires_at"`
}

type apiError struct {
	Error string `json:"error"`
}

func infoOf(p rollout.PairingInfo) pairingInfo {
	return pairingInfo{
		DisplayName: p.DisplayName, ManagerHost: p.ManagerHost, AgentAddress: p.AgentAddress,
		CAFingerprint: p.CAFingerprint, ServerName: p.ServerName, ProbingAllowed: p.ProbingAllowed, ExpiresAt: p.ExpiresAt.UTC(),
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// readCode decodes a pairing call's body; false has answered 400.
func readCode(w http.ResponseWriter, r *http.Request) (string, bool) {
	var req pairingRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, apiError{Error: "bad_request"})
		return "", false
	}
	return req.Code, true
}

// refuse answers a pairing call's refusal: every refusal the same 404,
// any other fault a 500 that is logged.
func (h *handler) refuse(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, rollout.ErrRefused) {
		writeJSON(w, http.StatusNotFound, apiError{Error: "pairing_refused"})
		return
	}
	h.log.ErrorContext(r.Context(), "rollout pairing", "err", err)
	writeJSON(w, http.StatusInternalServerError, apiError{Error: "internal"})
}

func (h *handler) servePreview(w http.ResponseWriter, r *http.Request) {
	code, ok := readCode(w, r)
	if !ok {
		return
	}
	p, err := h.deps.Service.Preview(r.Context(), code)
	if err != nil {
		h.refuse(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, infoOf(p))
}

func (h *handler) serveExchange(w http.ResponseWriter, r *http.Request) {
	code, ok := readCode(w, r)
	if !ok {
		return
	}
	ex, orgID, linkID, err := h.deps.Service.Exchange(r.Context(), code)
	if err != nil {
		h.refuse(w, r, err)
		return
	}
	if h.deps.Audit != nil {
		h.deps.Audit.RecordPairing(r.Context(), orgID, linkID, h.deps.ClientIP.FromRequest(r))
	}
	writeJSON(w, http.StatusOK, exchanged{pairingInfo: infoOf(ex.PairingInfo), EnrollmentToken: ex.EnrollmentToken, TokenExpiresAt: ex.TokenExpiresAt.UTC()})
}
