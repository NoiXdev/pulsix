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
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/noixdev/pulsix/internal/clientip"
	"github.com/noixdev/pulsix/internal/publicweb"
	"github.com/noixdev/pulsix/internal/safemd"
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
	// ClientIP resolves the client address through the trusted proxies.
	ClientIP *clientip.Resolver
	// Clock drives the rate limit and the cache; nil is time.Now.
	Clock func() time.Time
	Log   *slog.Logger
}

//go:embed assets
var assets embed.FS

var layout = template.Must(template.New("").ParseFS(assets, "assets/layout.html", "assets/maintenance.html", "assets/incidents.html"))

func pageSet(body string) *template.Template {
	return template.Must(template.Must(layout.Clone()).ParseFS(assets, "assets/"+body))
}

var (
	messagePage = pageSet("message.html")
	statusPage  = pageSet("page.html")
)

// csp allows no script at all, inline styles for the page's own
// stylesheet, images from the page's own origin (its logo, plan 5C-1 R4),
// nothing framed and no form (plan R7).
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
	}
	if h.log == nil {
		h.log = slog.Default()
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

// StatusHost reports whether host (a request's Host header) names a page
// in the host-name form: <slug>.<status domain>, port and one trailing dot
// ignored, with a label that can be a slug, never one of NotStatusHosts. The main listener hands such a
// request to this handler whatever its path (plan R4).
func (h *Handler) StatusHost(host string) bool {
	_, ok := h.hostSlug(host)
	return ok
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

// normalHost is a Host header or URL host without port, lower-cased,
// without one trailing dot.
func normalHost(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.TrimSuffix(strings.ToLower(host), ".")
}

// part is what a request asks of a page.
type part int

const (
	partPage part = iota
	partLogo
	partSummary
)

// partOf reads the path below a page's address: "" is the page, "/logo"
// its logo, "/summary.json" its feed (plan 5C-1 R4, R10).
func partOf(rest string) (part, bool) {
	switch rest {
	case "":
		return partPage, true
	case "/logo":
		return partLogo, true
	case "/summary.json":
		return partSummary, true
	}
	return 0, false
}

// route finds the slug a request asks for: the host-name form at "/",
// or /status/<slug> on any host that is not a page's own, each with the
// logo and the summary below it.
func (h *Handler) route(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.notFound(w, r)
		return
	}
	if slug, ok := h.hostSlug(r.Host); ok {
		rest := r.URL.Path
		if rest == "/" {
			rest = ""
		}
		p, ok := partOf(rest)
		if !ok {
			h.notFound(w, r)
			return
		}
		h.serve(w, r, slug, p, "/")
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
	h.serve(w, r, slug, p, "/status/"+slug+"/")
}

// limited spends one request of the address's budget, answering 429
// when it is gone.
func (h *Handler) limited(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := h.deps.ClientIP.FromRequest(r)
		if h.limit.Allow(ip) {
			next.ServeHTTP(w, r)
			return
		}
		remaining, _ := h.limit.Refused(ip)
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(remaining.Seconds())))))
		w.Header().Set("Cache-Control", "no-store")
		t := catalogue[publicweb.PickLang(r.Header.Get("Accept-Language"), "en", "en", "de")]
		h.render(w, r, http.StatusTooManyRequests, messagePage, view{T: t, Title: t.TooManyTitle, Heading: t.TooManyTitle, Body: t.TooManyBody})
	})
}

// notFound is the one answer for everything that is not a published page
// (plan R6): its bytes depend on the Accept-Language header only.
func (h *Handler) notFound(w http.ResponseWriter, r *http.Request) {
	t := catalogue[publicweb.PickLang(r.Header.Get("Accept-Language"), "en", "en", "de")]
	h.render(w, r, http.StatusNotFound, messagePage, view{T: t, Title: t.NotFoundTitle, Heading: t.NotFoundTitle, Body: t.NotFoundBody})
}

// serve answers one part of the page with slug from the cache, reading
// the page at most once per CacheTTL (plan R9). base is the page's own
// path ("/" on its host, "/status/<slug>/" otherwise), from which the
// logo's address is made.
func (h *Handler) serve(w http.ResponseWriter, r *http.Request, slug string, p part, base string) {
	if p == partSummary {
		// Before the lookup, so the headers never say whether a page
		// exists (plan 5C-1 R10).
		w.Header().Set("Access-Control-Allow-Origin", "*")
	}
	entry, age, ok := h.cache.get(slug)
	if !ok {
		pg, err := h.deps.Pages.PublicPage(r.Context(), slug)
		if err != nil {
			if !errors.Is(err, statuspages.ErrNotFound) {
				// Logged without the slug's page or organization; the
				// visitor sees the same 404 as for an unknown page, so a
				// fault reveals nothing either.
				h.log.ErrorContext(r.Context(), "status page", "err", err)
			}
			h.notFound(w, r)
			return
		}
		entry = h.cache.put(slug, pg)
	}
	// Browsers and proxies keep an answer only for the rest of its time
	// here, so nobody sees a page more than CacheTTL after it was read
	// (fix round 1, finding 4). Set only on a page's own answers: a 404
	// keeps the one 404's headers.
	maxAge := "public, max-age=" + strconv.Itoa(int((CacheTTL-age)/time.Second))
	switch p {
	case partLogo:
		h.serveLogo(w, r, slug, entry, maxAge)
	case partSummary:
		body, err := h.cache.rendered(entry, "summary", func() (string, error) { return summaryJSON(entry.page) })
		if err != nil {
			h.failed(w, r, err)
			return
		}
		w.Header().Set("Cache-Control", maxAge)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, body)
	default:
		h.servePage(w, r, entry, base, maxAge)
	}
}

// serveLogo answers the page's logo, read once per cache fill (plan 5C-1
// R5); a page without one answers the one 404.
func (h *Handler) serveLogo(w http.ResponseWriter, r *http.Request, slug string, entry *cachedPage, maxAge string) {
	if entry.page.LogoHash == "" {
		h.notFound(w, r)
		return
	}
	body, err := h.cache.rendered(entry, "logo", func() (string, error) {
		b, err := h.deps.Pages.PublicLogo(r.Context(), slug)
		if errors.Is(err, statuspages.ErrNotFound) {
			// Removed, or the page unpublished, since the page was read:
			// kept as an empty logo, so the miss is read once per fill
			// too (fix round 1, finding 4).
			return "", nil
		}
		return string(b), err
	})
	if err != nil {
		h.log.ErrorContext(r.Context(), "status page logo", "err", err)
		h.notFound(w, r)
		return
	}
	if body == "" {
		h.notFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", maxAge)
	w.Header().Set("Content-Type", "image/png")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, body)
}

// servePage answers the page's HTML in the visitor's language.
func (h *Handler) servePage(w http.ResponseWriter, r *http.Request, entry *cachedPage, base, maxAge string) {
	t := catalogue[publicweb.PickLang(r.Header.Get("Accept-Language"), entry.page.Language, "en", "de")]
	if t.Lang == "" {
		t = catalogue["en"]
	}
	logo := ""
	if entry.page.LogoHash != "" {
		logo = base + "logo?v=" + statuspages.ShortHash(entry.page.LogoHash)
	}
	body, err := h.cache.rendered(entry, "html|"+t.Lang+"|"+base, func() (string, error) {
		h.renders.Add(1)
		return execute(statusPage, pageView(t, entry.page, logo))
	})
	if err != nil {
		h.failed(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", maxAge)
	if entry.page.Indexable {
		// The page's owner lets search engines in (plan 5C-1 R9); every
		// other answer keeps noindex.
		w.Header().Del("X-Robots-Tag")
	}
	write(w, http.StatusOK, body)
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

// view is what the templates read.
type view struct {
	T       texts
	Title   string
	Heading string
	Body    string
	Page    statuspages.PublicPage
	Banner  string
	// The theme (plan 5C-1): Theme is the stylesheet the accent adds,
	// Band whether the header is a band, LogoURL the logo's address,
	// Indexable whether the robots meta tag is left out.
	Theme       template.CSS
	Band        bool
	LogoURL     string
	Indexable   bool
	Sections    []sectionView
	Maintenance []maintenanceView
	// Incidents and PastIncidents (plan 5B R12).
	Incidents, PastIncidents []incidentView
}

// incidentView is one incident (plan 5B R12).
type incidentView struct {
	Title       string
	Impact      statuspages.IncidentImpact
	ImpactLabel string
	StatusLabel string
	Affected    string
	Resolved    string
	Updates     []updateView
	// Earlier says how many older updates the page leaves out (ruling
	// R29), or is empty.
	Earlier string
}

// updateView is one update; Body is safemd's output, the one place the
// page writes HTML it did not escape itself (plan 5B R14).
type updateView struct {
	StatusLabel string
	When        string
	Body        template.HTML
}

// maintenanceView is one announced stretch (plan 5A-3 R10).
type maintenanceView struct {
	Title, Text string
	Active      bool
	Badge       string
	Span        string
}

type sectionView struct {
	Title      string
	Components []componentView
}

type componentView struct {
	Name, Description string
	State             statuspages.State
	StateLabel        string
	HistoryLabel      string
	UptimeText        string
	Bars              []barView
	// Incident marks a component an open incident affects (plan 5B R10).
	Incident bool
}

type barView struct {
	Colour statuspages.DayColour
	Title  string
}

// pageView lays the page out for the template in language t, with the
// logo at logoURL ("" without one).
func pageView(t texts, p statuspages.PublicPage, logoURL string) view {
	v := view{
		T: t, Title: p.Name, Page: p, Banner: p.Labels.BannerLabel(t.Lang, p.Overall),
		LogoURL: logoURL, Indexable: p.Indexable,
	}
	v.Theme, v.Band = themeCSS(p.AccentColor)
	for _, s := range p.Sections {
		sv := sectionView{Title: s.Title}
		for _, c := range s.Components {
			// With nothing observed the page shows "—" (the spec; fix
			// round 1, finding 6), and the summary label says it in words.
			uptime, spoken := t.UptimeUnknown, t.UptimeUnread
			if c.UptimeKnown {
				uptime = fmt.Sprintf(t.Uptime, t.percent(c.Uptime))
				spoken = uptime
			}
			cv := componentView{
				Name: c.Name, Description: c.Description, State: c.State, StateLabel: p.Labels.StateLabel(t.Lang, c.State),
				UptimeText: uptime, HistoryLabel: fmt.Sprintf(t.HistoryLabel, c.Name, spoken), Incident: c.Incident,
			}
			for _, d := range c.Days {
				cv.Bars = append(cv.Bars, barView{Colour: d.Colour, Title: t.tooltip(d)})
			}
			sv.Components = append(sv.Components, cv)
		}
		v.Sections = append(v.Sections, sv)
	}
	for _, m := range p.Maintenance {
		badge := t.Scheduled
		if m.Active {
			badge = t.InProgress
		}
		v.Maintenance = append(v.Maintenance, maintenanceView{Title: m.Title, Text: m.Text, Active: m.Active, Badge: badge, Span: t.span(m.Start, m.End)})
	}
	for _, inc := range p.Incidents {
		v.Incidents = append(v.Incidents, t.incident(inc, p.Labels))
	}
	for _, inc := range p.PastIncidents {
		v.PastIncidents = append(v.PastIncidents, t.incident(inc, p.Labels))
	}
	return v
}

// impactState is the state whose label names an impact.
var impactState = map[statuspages.IncidentImpact]statuspages.State{
	statuspages.ImpactDegraded: statuspages.StateDegraded, statuspages.ImpactOutage: statuspages.StateOutage,
}

// incident lays one incident out in language t.
// The impact reads with the page's word for that state, so badge, banner
// and incident agree (5C-1 fix round 1, finding 6).
func (t texts) incident(inc statuspages.PublicIncident, labels statuspages.Labels) incidentView {
	iv := incidentView{
		Title: inc.Title, Impact: inc.Impact, ImpactLabel: labels.StateLabel(t.Lang, impactState[inc.Impact]), StatusLabel: t.IncidentStatus[inc.Status],
	}
	if len(inc.Components) > 0 {
		iv.Affected = fmt.Sprintf(t.Affected, strings.Join(inc.Components, ", "))
	}
	if !inc.ResolvedAt.IsZero() {
		iv.Resolved = fmt.Sprintf(t.ResolvedAt, t.moment(inc.ResolvedAt))
	}
	switch n := inc.EarlierUpdates; {
	case n == 1:
		iv.Earlier = t.EarlierOne
	case n > 1:
		iv.Earlier = fmt.Sprintf(t.EarlierMany, n)
	}
	for _, u := range inc.Updates {
		//nolint:gosec // safemd.Render escapes everything outside its fuzzed allow-list (plan 5B R14).
		iv.Updates = append(iv.Updates, updateView{StatusLabel: t.IncidentStatus[u.Status], When: t.moment(u.At), Body: template.HTML(safemd.Render(u.Body))})
	}
	return iv
}
