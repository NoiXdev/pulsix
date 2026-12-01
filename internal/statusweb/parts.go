package statusweb

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/publicweb"
	"github.com/noixdev/pulsix/internal/statuspages"
)

// The parts of a published page (plan 5C-1 R4, R10): its HTML, its logo
// and its summary feed, each answered from the page's cache entry.

// part is what a request asks of a page.
type part int

const (
	partPage part = iota
	partLogo
	partSummary
	// partConfirm and partUnsubscribe are a subscription mail's links
	// (plan 5C-3 R5).
	partConfirm
	partUnsubscribe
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
	case "/confirm":
		return partConfirm, true
	case "/unsubscribe":
		return partUnsubscribe, true
	}
	return 0, false
}

// pageRef names a page by its slug or by the verified custom domain that
// serves it with the page the domain index names (plan 5C-2 R9; fix
// round 1, I1).
type pageRef struct {
	slug, domain string
	page         uuid.UUID
}

// key is the page's cache key: the domain with its page, or the slug,
// which never meet (a domain has a dot, a slug none).
func (ref pageRef) key() string {
	if ref.domain != "" {
		return domainKey(ref.domain, ref.page)
	}
	return ref.slug
}

func (h *Handler) readPage(ctx context.Context, ref pageRef) (statuspages.PublicPage, error) {
	if ref.domain != "" {
		return h.deps.Domains.PublicPageByDomain(ctx, ref.domain, ref.page)
	}
	return h.deps.Pages.PublicPage(ctx, ref.slug)
}

func (h *Handler) readLogo(ctx context.Context, ref pageRef) ([]byte, error) {
	if ref.domain != "" {
		return h.deps.Domains.PublicLogoByDomain(ctx, ref.domain, ref.page)
	}
	return h.deps.Pages.PublicLogo(ctx, ref.slug)
}

// serve answers one part of the page ref names from the cache, reading
// the page at most once per CacheTTL (plan R9). base is the page's own
// path ("/" on its host, "/status/<slug>/" otherwise), from which the
// logo's address is made.
func (h *Handler) serve(w http.ResponseWriter, r *http.Request, ref pageRef, p part, base string) {
	switch {
	case p == partConfirm || p == partUnsubscribe:
		// Before the lookup: a link's answer never says whether the page
		// exists (plan 5C-3 R5).
		h.serveLink(w, r, p, base == "/")
		return
	case r.Method == http.MethodPost && p != partPage:
		h.notFound(w, r)
		return
	}
	if p == partSummary {
		// Before the lookup, so the headers never say whether a page
		// exists (plan 5C-1 R10).
		w.Header().Set("Access-Control-Allow-Origin", "*")
	}
	entry, age, ok := h.cache.get(ref.key())
	if !ok {
		pg, err := h.readPage(r.Context(), ref)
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
		entry = h.cache.put(ref.key(), pg)
	}
	// Browsers and proxies keep an answer only for the rest of its time
	// here, so nobody sees a page more than CacheTTL after it was read
	// (fix round 1, finding 4). Set only on a page's own answers: a 404
	// keeps the one 404's headers.
	maxAge := "public, max-age=" + strconv.Itoa(int((CacheTTL-age)/time.Second))
	switch p {
	case partLogo:
		h.serveLogo(w, r, ref, entry, maxAge)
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
		if r.Method == http.MethodPost {
			h.subscribe(w, r, ref, entry, formAction(base))
			return
		}
		h.servePage(w, r, entry, base, maxAge)
	}
}

// formAction is the page's own path, where its form posts: base without
// its trailing slash, "/" on a page host (plan 5C-3 R8).
func formAction(base string) string {
	if a := strings.TrimSuffix(base, "/"); a != "" {
		return a
	}
	return "/"
}

// serveLogo answers the page's logo, read once per cache fill (plan 5C-1
// R5); a page without one answers the one 404.
func (h *Handler) serveLogo(w http.ResponseWriter, r *http.Request, ref pageRef, entry *cachedPage, maxAge string) {
	if entry.page.LogoHash == "" {
		h.notFound(w, r)
		return
	}
	body, err := h.cache.rendered(entry, "logo", func() (string, error) {
		b, err := h.readLogo(r.Context(), ref)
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
		return execute(statusPage, pageView(t, entry.page, logo, formAction(base)))
	})
	if err != nil {
		h.failed(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", maxAge)
	if entry.page.Subscribe {
		h.withFormAction(w, r, formAction(base), base == "/")
	}
	if entry.page.Indexable {
		// The page's owner lets search engines in (plan 5C-1 R9); every
		// other answer keeps noindex.
		w.Header().Del("X-Robots-Tag")
	}
	write(w, http.StatusOK, body)
}
