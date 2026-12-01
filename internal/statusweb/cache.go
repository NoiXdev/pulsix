package statusweb

import (
	"sync"
	"time"

	"github.com/noixdev/pulsix/internal/statuspages"
)

// Cache bounds (plan 5A-2 R9; 5B fix round 3, R2-2).
const (
	// CacheTTL is how long a page read is served again; the same as the
	// answers' max-age.
	CacheTTL = 30 * time.Second
	// cacheMax is the most pages kept; a full cache is cleared.
	cacheMax = 256
	// cacheBudget bounds the bytes kept, models and renders together;
	// past it the oldest pages go first.
	cacheBudget = 256 << 20
	// renderMax is the largest render kept; a larger one is served and
	// rendered again for the next visitor.
	renderMax = 4 << 20
)

// pageCache keeps published pages' read models for CacheTTL by slug, so
// the database sees one read per page and 30 s however many people look,
// and with each its rendered HTML per language, so the page, its Markdown
// included, is rendered once per language and fill, not per visitor (5B
// fix round 2, N1b). What it keeps stays under budget bytes (fix round 3,
// R2-2). Unknown slugs are never kept: they cannot fill it.
type pageCache struct {
	mu    sync.Mutex
	now   func() time.Time
	pages map[string]*cachedPage
	// bytes is the estimated size of everything kept; budget and
	// renderMax are cacheBudget and renderMax (tests set smaller ones).
	bytes, budget, renderMax int
}

type cachedPage struct {
	slug string
	page statuspages.PublicPage
	at   time.Time
	// size is what this entry adds to the cache's bytes (guarded by the
	// cache's mutex).
	size int
	mu   sync.Mutex
	// out holds what was made from the model, by key: a page's HTML per
	// language and form, the summary feed, the logo (plan 5C-1 R5, R10).
	out map[string]string
}

func newPageCache(now func() time.Time) *pageCache {
	return &pageCache{now: now, pages: map[string]*cachedPage{}, budget: cacheBudget, renderMax: renderMax}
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
		c.drop(p)
		return nil, 0, false
	}
	return p, age, true
}

// put keeps p and answers its entry.
func (c *pageCache) put(slug string, p statuspages.PublicPage) *cachedPage {
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.pages[slug]; ok {
		c.drop(old)
	}
	if len(c.pages) >= cacheMax {
		clear(c.pages)
		c.bytes = 0
	}
	e := &cachedPage{slug: slug, page: p, at: c.now(), size: modelBytes(p), out: map[string]string{}}
	c.pages[slug] = e
	c.bytes += e.size
	c.trim()
	return e
}

// rendered answers what e holds under key (a page's HTML in one
// language and form, the summary, the logo), making it with render the
// first time; visitors asking at once wait for that one render. A render
// over renderMax, or one for an entry no longer kept, is answered but not
// kept.
func (c *pageCache) rendered(e *cachedPage, key string, render func() (string, error)) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if out, ok := e.out[key]; ok {
		return out, nil
	}
	out, err := render()
	if err != nil || len(out) > c.renderMax {
		return out, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pages[e.slug] != e {
		return out, nil
	}
	e.out[key] = out
	e.size += len(out)
	c.bytes += len(out)
	c.trim()
	return out, nil
}

// dropWhere forgets every page whose key matches (plan 5C-2 R10, R11).
func (c *pageCache) dropWhere(match func(key string) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, e := range c.pages {
		if match(key) {
			c.drop(e)
		}
	}
}

// drop forgets e; c.mu is held.
func (c *pageCache) drop(e *cachedPage) {
	if c.pages[e.slug] == e {
		delete(c.pages, e.slug)
		c.bytes -= e.size
	}
}

// trim drops the oldest pages until the kept bytes fit the budget; c.mu
// is held.
func (c *pageCache) trim() {
	for c.bytes > c.budget && len(c.pages) > 0 {
		var oldest *cachedPage
		for _, e := range c.pages {
			if oldest == nil || e.at.Before(oldest.at) {
				oldest = e
			}
		}
		c.drop(oldest)
	}
}

// modelBytes estimates what a page's read model holds: its texts, and a
// fixed share per component day.
func modelBytes(p statuspages.PublicPage) int {
	n := len(p.Name) + len(p.Description)
	for _, s := range p.Sections {
		n += len(s.Title)
		for _, comp := range s.Components {
			n += len(comp.Name) + len(comp.Description) + 64*len(comp.Days)
			for _, d := range comp.Days {
				for _, title := range d.Incidents {
					n += len(title)
				}
			}
		}
	}
	for _, m := range p.Maintenance {
		n += len(m.Title) + len(m.Text)
	}
	for _, list := range [][]statuspages.PublicIncident{p.Incidents, p.PastIncidents} {
		for _, inc := range list {
			n += len(inc.Title)
			for _, comp := range inc.Components {
				n += len(comp)
			}
			for _, u := range inc.Updates {
				n += len(u.Body) + len(u.Status)
			}
		}
	}
	return n
}
