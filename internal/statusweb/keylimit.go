package statusweb

import (
	"sync"
	"time"
)

// keyLimiter is a fixed-window counter per string key, in process, for
// limits that are not per client address (plan 5C-3 R7: per e-mail
// address, keyed by its hash). Its table is bounded like clientip's.
type keyLimiter struct {
	mu     sync.Mutex
	now    func() time.Time
	limit  int
	window time.Duration
	seen   map[string]*keyWindow
}

type keyWindow struct {
	start time.Time
	count int
}

// maxKeys bounds the table; once full, expired windows go, then the
// oldest.
const maxKeys = 10000

func newKeyLimiter(limit int, per time.Duration, now func() time.Time) *keyLimiter {
	return &keyLimiter{now: now, limit: limit, window: per, seen: map[string]*keyWindow{}}
}

// allow counts one call for k; false, with how much of the window still
// runs, when k's budget is spent.
func (l *keyLimiter) allow(k string) (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if w, ok := l.seen[k]; ok && now.Sub(w.start) < l.window {
		if w.count >= l.limit {
			return l.window - now.Sub(w.start), false
		}
		w.count++
		return 0, true
	}
	if len(l.seen) >= maxKeys {
		l.makeRoom(now)
	}
	l.seen[k] = &keyWindow{start: now, count: 1}
	return 0, true
}

// spent reports whether k's budget for the current window is used up,
// counting nothing.
func (l *keyLimiter) spent(k string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	w, ok := l.seen[k]
	return ok && l.now().Sub(w.start) < l.window && w.count >= l.limit
}

func (l *keyLimiter) makeRoom(now time.Time) {
	oldest, oldestStart := "", time.Time{}
	for k, w := range l.seen {
		if now.Sub(w.start) >= l.window {
			delete(l.seen, k)
			continue
		}
		if oldest == "" || w.start.Before(oldestStart) {
			oldest, oldestStart = k, w.start
		}
	}
	if len(l.seen) >= maxKeys {
		delete(l.seen, oldest)
	}
}
