package browserpush

import (
	"sync"
	"time"

	"github.com/google/uuid"
)

// Rate limits of the person's push actions (fix round 1, F2): turning a
// browser on and the test each make the manager talk to push services.
const (
	// RateLimit is how many of one action a person may take per
	// RateWindow on one manager.
	RateLimit  = 10
	RateWindow = time.Minute
)

type limitKey struct {
	user   uuid.UUID
	action string
}

// limiter counts a person's actions in a sliding window, per manager.
type limiter struct {
	mu   sync.Mutex
	now  func() time.Time
	seen map[limitKey][]time.Time
}

func newLimiter(now func() time.Time) *limiter {
	return &limiter{now: now, seen: map[limitKey][]time.Time{}}
}

// allow records one action of user and reports whether it is within the
// limit; a refused action is not counted.
func (l *limiter) allow(user uuid.UUID, action string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	k := limitKey{user, action}
	kept := l.seen[k][:0]
	for _, t := range l.seen[k] {
		if now.Sub(t) < RateWindow {
			kept = append(kept, t)
		}
	}
	if len(kept) >= RateLimit {
		l.seen[k] = kept
		return false
	}
	l.seen[k] = append(kept, now)
	return true
}
