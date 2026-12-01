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
// the database sees one read per page and 30 s however many people look,
// and with each its rendered HTML per language, so the page, its Markdown
// included, is rendered once per language and fill, not per visitor (5B
// fix round 2, N1b). Unknown slugs are never kept: they cannot fill it.
type pageCache struct {
	mu    sync.Mutex
	now   func() time.Time
	pages map[string]*cachedPage
}

type cachedPage struct {
	page statuspages.PublicPage
	at   time.Time
	mu   sync.Mutex
	html map[string]string // by language
}

func newPageCache(now func() time.Time) *pageCache {
	return &pageCache{now: now, pages: map[string]*cachedPage{}}
}

// get answers a kept page and how long it has been kept.
func (c *pageCache) get(slug string) (*cachedPage, time.Duration, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.pages[slug]
	if !ok {
		return nil, 0, false
	}
	age := c.now().Sub(p.at)
	if age < 0 || age >= CacheTTL {
		delete(c.pages, slug)
		return nil, 0, false
	}
	return p, age, true
}

// put keeps p and answers its entry.
func (c *pageCache) put(slug string, p statuspages.PublicPage) *cachedPage {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.pages) >= cacheMax {
		clear(c.pages)
	}
	e := &cachedPage{page: p, at: c.now(), html: map[string]string{}}
	c.pages[slug] = e
	return e
}

// rendered answers the page's HTML in lang, rendering it with render the
// first time; visitors asking at once wait for that one render.
func (e *cachedPage) rendered(lang string, render func() (string, error)) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if out, ok := e.html[lang]; ok {
		return out, nil
	}
	out, err := render()
	if err != nil {
		return "", err
	}
	e.html[lang] = out
	return out, nil
}
