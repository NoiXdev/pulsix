package statusweb

import (
	"sync"
	"time"

	"github.com/noixdev/pulsix/internal/statuspages"
)

// Cache bounds (plan 5A-2 R9).
const (
	// CacheTTL is how long a page read is served again; the same as the
	// answers' max-age.
	CacheTTL = 30 * time.Second
	// cacheMax is the most pages kept; a full cache is cleared.
	cacheMax = 256
)

// pageCache keeps published pages' read models for CacheTTL by slug, so
// the database sees one read per page and 30 s however many people look.
// Unknown slugs are never kept: they cannot fill it.
type pageCache struct {
	mu    sync.Mutex
	now   func() time.Time
	pages map[string]cachedPage
}

type cachedPage struct {
	page statuspages.PublicPage
	at   time.Time
}

func newPageCache(now func() time.Time) *pageCache {
	return &pageCache{now: now, pages: map[string]cachedPage{}}
}

// get answers a kept page and how long it has been kept.
func (c *pageCache) get(slug string) (statuspages.PublicPage, time.Duration, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.pages[slug]
	if !ok {
		return statuspages.PublicPage{}, 0, false
	}
	age := c.now().Sub(p.at)
	if age < 0 || age >= CacheTTL {
		delete(c.pages, slug)
		return statuspages.PublicPage{}, 0, false
	}
	return p.page, age, true
}

func (c *pageCache) put(slug string, p statuspages.PublicPage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.pages) >= cacheMax {
		clear(c.pages)
	}
	c.pages[slug] = cachedPage{page: p, at: c.now()}
}
