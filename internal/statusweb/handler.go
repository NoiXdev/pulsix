// Package statusweb is the public face of status pages (backlog 5.1, 5.5;
// spec docs/superpowers/specs/2026-12-01-status-pages-design.md, "Serving";
// plan docs/superpowers/plans/2026-12-01-status-pages-5A-2.md): a
// published page, server-rendered without script, at /status/<slug> and,
// with a status domain, at the root of <slug>.<status domain>. Nothing else
// is reachable through this handler: it is what PULSIX_STATUS_LISTEN
// serves, and what the main listener hands status requests to when that
// listener is not set.
//
// Everything here is anonymous: every answer that is not a page is the
// same 404 (plan R6), every response carries strict headers (R7), every
// address is rate limited (R8), and a page is read at most once per 30 s
// whatever the number of visitors (R9).
package statusweb

import (
	"context"
	"embed"
	"html/template"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/clientip"
	"github.com/noixdev/pulsix/internal/publicweb"
	"github.com/noixdev/pulsix/internal/statuspages"
)

// Pages is the slice of statuspages.Service the handler reads.
type Pages interface {
	PublicPage(ctx context.Context, slug string) (statuspages.PublicPage, error)
	// PublicLogo reads a published page's logo (plan 5C-1 R5).
	PublicLogo(ctx context.Context, slug string) ([]byte, error)
}

// Rate limit per client address (plan R8).
const (
	RateLimit   = 120
	LimitWindow = time.Minute
)

// Deps wires the handler.
type Deps struct {
	Pages Pages
	// Domain is PULSIX_STATUS_DOMAIN; empty turns the host-name form off.
	Domain string
	// NotStatusHosts are hosts (a host name, host:port or a URL) that are
	// never a page's even when they sit under Domain: the web
	// interface's and the rollout links' (plan R4).
	NotStatusHosts []string
	// Domains serves the verified custom domains (plan 5C-2); nil serves
	// none.
	Domains DomainPages
	// Subscriptions takes the visitors' subscriptions (plan 5C-3); nil
	// answers the one 404 to every POST and subscription link.
	Subscriptions Subscriptions
	// PathOrigins are the base URLs path-form pages are reached at (the
	// status pages' and the web interface's); a path-form form may post
	// to their origins (fix round 2, N2). Empty uses the Host header.
	PathOrigins []string
	// ClientIP resolves the client address through the trusted proxies.
	ClientIP *clientip.Resolver
	// Clock drives the rate limit and the cache; nil is time.Now.
	Clock func() time.Time
	Log   *slog.Logger
}

//go:embed assets
var assets embed.FS

var layout = template.Must(template.New("").ParseFS(assets, "assets/layout.html", "assets/maintenance.html", "assets/incidents.html", "assets/subscribe.html"))

func pageSet(body string) *template.Template {
	return template.Must(template.Must(layout.Clone()).ParseFS(assets, "assets/"+body))
}

var (
	messagePage = pageSet("message.html")
	statusPage  = pageSet("page.html")
	// noticePage answers the subscription form and the mails' links
	// (plan 5C-3).
	noticePage = pageSet("notice.html")
)

// csp allows no script at all, inline styles for the page's own
// stylesheet, images from the page's own origin (its logo, plan 5C-1 R4),
// nothing framed and no form (plan R7). An answer that holds a form names
// its own URL as the one place the form may post to (withFormAction).
const csp = "default-src 'none'; style-src 'unsafe-inline'; img-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// cacheable is the Cache-Control of a page and of the 404.
const cacheable = "public, max-age=30"

// Handler serves status pages.
type Handler struct {
	deps    Deps
	limit   *clientip.Limiter
	cache   *pageCache
	log     *slog.Logger
	handler http.Handler
	exclude map[string]bool
	// domains is the custom domain index; nil without Deps.Domains.
	domains *domainIndex
	// subs are the subscription limits (plan 5C-3 R7).
	subs subscriptionLimits
	// pathOrigins are Deps.PathOrigins' origins.
	pathOrigins []string
	// renders counts pages rendered into the cache (a test observes it).
	renders atomic.Int64
}

// New builds the handler.
func New(deps Deps) *Handler {
	if deps.Clock == nil {
		deps.Clock = time.Now
	}
	if deps.ClientIP == nil {
		deps.ClientIP = clientip.New(nil)
	}
	h := &Handler{
		deps: deps, log: deps.Log,
		limit:   clientip.NewLimiter(RateLimit, LimitWindow, deps.Clock),
		cache:   newPageCache(deps.Clock),
		exclude: map[string]bool{},
		subs:    newSubscriptionLimits(deps.Clock),
		// The origins path-form forms post to (fix round 2, N2).
		pathOrigins: originsOf(deps.PathOrigins),
	}
	if h.log == nil {
		h.log = slog.Default()
	}
	if deps.Domains != nil {
		h.domains = &domainIndex{load: deps.Domains.PublicDomains, now: deps.Clock, log: h.log, refreshed: func(claims map[string]uuid.UUID) {
			// A domain no longer served leaves the cache with the index
			// (plan 5C-2 R10).
			// A page no longer serving its domain leaves the cache with
			// the index (plan 5C-2 R10; fix round 1, I1).
			h.cache.dropWhere(func(key string) bool {
				domain, page, _ := strings.Cut(key, "#")
				return isDomainKey(key) && (claims[domain] == uuid.Nil || claims[domain].String() != page)
			})
		}}
	}
	for _, host := range deps.NotStatusHosts {
		if u, err := url.Parse(host); err == nil && u.Host != "" {
			host = u.Host
		}
		h.exclude[normalHost(host)] = true
	}
	var inner http.Handler = http.HandlerFunc(h.route)
	inner = h.limited(inner)
	inner = publicweb.Headers(publicweb.Policy{CSP: csp, CacheControl: cacheable, Robots: "noindex, nofollow"})(inner)
	h.handler = publicweb.Recoverer(h.log, "status page", func(p string) string { return p })(inner)
	return h
}

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.handler.ServeHTTP(w, r) }

// StatusHost reports whether host (a request's Host header) is a page's
// own: <slug>.<status domain>, port and one trailing dot ignored, with a
// label that can be a slug, or a custom domain whose control was proven
// (verified now or before; a claim never verified changes nothing, plan
// 5C-2 fix round 1, C1); never one of NotStatusHosts. The main listener hands
// such a request to this handler whatever its path (plan R4).
func (h *Handler) StatusHost(ctx context.Context, host string) bool {
	if _, ok := h.hostSlug(host); ok {
		return true
	}
	_, proven, _ := h.customDomain(ctx, host)
	return proven
}

func (h *Handler) hostSlug(host string) (string, bool) {
	if h.deps.Domain == "" {
		return "", false
	}
	host = normalHost(host)
	if h.exclude[host] {
		return "", false
	}
	label, ok := strings.CutSuffix(host, "."+h.deps.Domain)
	// Only a label that can be a slug is a page's: the reserved words
	// (www, api, admin, …) and names no slug can take stay the manager's
	// own on the main listener (fix round 1, finding 5).
	if !ok || strings.Contains(label, ".") || statuspages.ValidateSlug(label) != nil {
		return "", false
	}
	return label, true
}

// normalHost is a Host header or URL host without port, its ASCII
// letters lower-cased, without one trailing dot. A host with any byte
// outside ASCII is "", which names nothing: strings.ToLower would map
// some of them onto ASCII letters (plan 5C-2 R9).
func normalHost(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	b := []byte(host)
	for i, c := range b {
		switch {
		case c >= 0x80:
			return ""
		case 'A' <= c && c <= 'Z':
			b[i] = c + ('a' - 'A')
		}
	}
	return strings.TrimSuffix(string(b), ".")
}

// route finds the page a request asks for: the host-name form or a
// verified custom domain at "/", or /status/<slug> on any host that is
// not a page's own, each with the logo and the summary below it.
func (h *Handler) route(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodPost {
		h.notFound(w, r)
		return
	}
	if slug, ok := h.hostSlug(r.Host); ok {
		h.serveHost(w, r, pageRef{slug: slug})
		return
	}
	if name, _, page := h.customDomain(r.Context(), r.Host); page != uuid.Nil {
		h.serveHost(w, r, pageRef{domain: name, page: page})
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, "/status/")
	if !ok {
		h.notFound(w, r)
		return
	}
	slug, below := rest, ""
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		slug, below = rest[:i], rest[i:]
	}
	p, ok := partOf(below)
	if !ok || slug == "" {
		h.notFound(w, r)
		return
	}
	h.serve(w, r, pageRef{slug: slug}, p, "/status/"+slug+"/")
}

// serveHost answers a page's own host: the page at "/", its logo and its
// summary below it, the one 404 for every other path.
func (h *Handler) serveHost(w http.ResponseWriter, r *http.Request, ref pageRef) {
	rest := r.URL.Path
	if rest == "/" {
		rest = ""
	}
	p, ok := partOf(rest)
	if !ok {
		h.notFound(w, r)
		return
	}
	h.serve(w, r, ref, p, "/")
}

// limited spends one request of the address's budget, answering 429
// when it is gone.
func (h *Handler) limited(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := h.deps.ClientIP.FromRequest(r)
		if h.oneClick(r) || h.limit.Allow(ip) {
			next.ServeHTTP(w, r)
			return
		}
		remaining, _ := h.limit.Refused(ip)
		h.tooMany(w, r, remaining)
	})
}

// notFound is the one answer for everything that is not a published page
// (plan R6): its bytes depend on the Accept-Language header only.
func (h *Handler) notFound(w http.ResponseWriter, r *http.Request) {
	t := catalogue[publicweb.PickLang(r.Header.Get("Accept-Language"), "en", "en", "de")]
	h.render(w, r, http.StatusNotFound, messagePage, view{T: t, Title: t.NotFoundTitle, Heading: t.NotFoundTitle, Body: t.NotFoundBody})
}

func (h *Handler) render(w http.ResponseWriter, r *http.Request, status int, tpl *template.Template, v view) {
	body, err := execute(tpl, v)
	if err != nil {
		h.failed(w, r, err)
		return
	}
	write(w, status, body)
}

// execute renders a page.
func execute(tpl *template.Template, v view) (string, error) {
	var b strings.Builder
	if err := tpl.ExecuteTemplate(&b, "layout", v); err != nil {
		return "", err
	}
	return b.String(), nil
}

// failed answers a page that did not render.
func (h *Handler) failed(w http.ResponseWriter, r *http.Request, err error) {
	h.log.ErrorContext(r.Context(), "render status page", "err", err)
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, "internal error", http.StatusInternalServerError)
}

// write sends a rendered page.
func write(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Vary", "Accept-Language")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}
