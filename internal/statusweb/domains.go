package statusweb

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/publicweb"
	"github.com/noixdev/pulsix/internal/statuspages"
)

// Custom domains (backlog 5.2; plan 5C-2 R9-R12): which hosts are claimed
// and which of them a page serves, read at most every DomainRefresh and at
// once after a change on this manager.

// DomainPages is the slice of statuspages.Service custom domains need.
type DomainPages interface {
	PublicPageByDomain(ctx context.Context, domain string, page uuid.UUID) (statuspages.PublicPage, error)
	PublicLogoByDomain(ctx context.Context, domain string, page uuid.UUID) ([]byte, error)
	PublicDomains(ctx context.Context) (map[string]uuid.UUID, error)
}

const (
	// DomainRefresh is the oldest the domain index gets while requests
	// need it (plan R10); another manager's change shows within it.
	DomainRefresh = 5 * time.Second
	// domainLoadTimeout bounds one read of the index.
	domainLoadTimeout = 2 * time.Second
)

// domainSnap is one read of the proven domains: domain → the page serving
// it, uuid.Nil while none does (fix round 1, C1).
type domainSnap struct {
	at     time.Time
	claims map[string]uuid.UUID
	// stale marks a snapshot a local change invalidated: the next request
	// waits for a fresh read instead of using it.
	stale bool
}

// domainIndex keeps the claims. Reads are lock-free; one request at a
// time refreshes an old snapshot while the others use it, and every
// request waits for the first read and for the read after a local change.
type domainIndex struct {
	load      func(ctx context.Context) (map[string]uuid.UUID, error)
	now       func() time.Time
	log       *slog.Logger
	refreshed func(claims map[string]uuid.UUID)
	mu        sync.Mutex
	cur       atomic.Pointer[domainSnap]
}

func (x *domainIndex) snapshot(ctx context.Context) *domainSnap {
	s := x.cur.Load()
	if s != nil && !s.stale {
		if age := x.now().Sub(s.at); age >= 0 && age < DomainRefresh {
			return s
		}
		if !x.mu.TryLock() {
			return s
		}
	} else {
		x.mu.Lock()
	}
	defer x.mu.Unlock()
	if now := x.cur.Load(); now != s && now != nil && !now.stale {
		return now
	}
	lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), domainLoadTimeout)
	defer cancel()
	claims, err := x.load(lctx)
	if err != nil {
		x.log.ErrorContext(ctx, "status page domains", "err", err)
		// Keep the last claims and retry after DomainRefresh; after a
		// local change nothing is served until a read succeeds, though
		// the claims still keep the web interface away (plan R12).
		claims = map[string]uuid.UUID{}
		if s != nil {
			for d, page := range s.claims {
				if s.stale {
					page = uuid.Nil
				}
				claims[d] = page
			}
		}
	}
	next := &domainSnap{at: x.now(), claims: claims}
	x.cur.Store(next)
	if err == nil && x.refreshed != nil {
		x.refreshed(claims)
	}
	return next
}

// invalidate makes the next request wait for a fresh read.
func (x *domainIndex) invalidate() {
	for {
		s := x.cur.Load()
		next := &domainSnap{stale: true}
		if s != nil {
			next.claims, next.at = s.claims, s.at
		}
		if x.cur.CompareAndSwap(s, next) {
			return
		}
	}
}

// customDomain answers the custom domain host names, whether its control
// was proven (verified now or before: only such a domain changes routing,
// fix round 1, C1) and the page serving it (uuid.Nil while none does).
// The installation's own hosts and everything at or under the status
// domain are never a custom domain (plan R9).
func (h *Handler) customDomain(ctx context.Context, host string) (name string, proven bool, page uuid.UUID) {
	if h.domains == nil {
		return "", false, uuid.Nil
	}
	name = normalHost(host)
	if name == "" || h.exclude[name] || !strings.Contains(name, ".") {
		return "", false, uuid.Nil
	}
	if d := h.deps.Domain; d != "" && (name == d || strings.HasSuffix(name, "."+d)) {
		return "", false, uuid.Nil
	}
	// A name no claim can have (an IP literal, a loopback name, a label
	// the domain rules refuse) never reads the index, so probes by
	// address stay free of the database (fix round 1, M2).
	if n, err := statuspages.NormalizeDomain(name, statuspages.DomainRules{}); err != nil || n != name {
		return "", false, uuid.Nil
	}
	page, proven = h.domains.snapshot(ctx).claims[name]
	return name, proven, page
}

// DomainsChanged drops the domain index and every page kept by a domain,
// so a removed, changed or unverified domain answers 404 from the next
// request on (plan R11). statuspages.Domains calls it on every change.
func (h *Handler) DomainsChanged() {
	if h.domains == nil {
		return
	}
	h.domains.invalidate()
	h.cache.dropWhere(isDomainKey)
}

// isDomainKey tells a cache key made from a domain from one made from a
// slug: domains always have a dot, slugs never.
func isDomainKey(key string) bool { return strings.Contains(key, ".") }

// domainKey is the cache key of the page serving domain: the domain and
// the page, so a domain taken over by another page never answers the old
// page from the cache (fix round 1, I1).
func domainKey(domain string, page uuid.UUID) string { return domain + "#" + page.String() }

// Refusing is the answer for page hosts on a listener that serves no
// status page: the main one when PULSIX_STATUS_LISTEN is set (plan R12).
type Refusing struct {
	h       *Handler
	handler http.Handler
}

// Refusing builds the refusing handler: every request it gets answers
// the one 404, with the same headers and rate limit as the pages.
func (h *Handler) Refusing() *Refusing {
	var inner http.Handler = http.HandlerFunc(h.notFound)
	inner = h.limited(inner)
	inner = publicweb.Headers(publicweb.Policy{CSP: csp, CacheControl: cacheable, Robots: "noindex, nofollow"})(inner)
	return &Refusing{h: h, handler: publicweb.Recoverer(h.log, "status page", func(p string) string { return p })(inner)}
}

// ServeHTTP implements http.Handler.
func (rf *Refusing) ServeHTTP(w http.ResponseWriter, r *http.Request) { rf.handler.ServeHTTP(w, r) }

// StatusHost reports whether host is a page host the listener must keep
// away from everything else.
func (rf *Refusing) StatusHost(ctx context.Context, host string) bool {
	return rf.h.StatusHost(ctx, host)
}
