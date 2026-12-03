package statusweb

import (
	"strconv"
	"testing"
	"time"
)

// TestKeyLimiterCountsPerKeyAndWindow: a key gets limit calls per window
// and is told how much of it still runs; another key has its own budget,
// and a new window starts a new one.
func TestKeyLimiterCountsPerKeyAndWindow(t *testing.T) {
	now := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	l := newKeyLimiter(2, time.Minute, func() time.Time { return now })
	for i := range 2 {
		if _, ok := l.allow("a"); !ok {
			t.Fatalf("call %d of a refused", i+1)
		}
	}
	now = now.Add(20 * time.Second)
	if wait, ok := l.allow("a"); ok || wait != 40*time.Second {
		t.Fatalf("third call of a = %v, %v; want refused with 40s left", wait, ok)
	}
	if _, ok := l.allow("b"); !ok {
		t.Fatal("b refused for a's calls")
	}
	now = now.Add(40 * time.Second)
	if _, ok := l.allow("a"); !ok {
		t.Fatal("a refused in a new window")
	}
}

// TestKeyLimiterBoundsItsTable: a full table drops the expired windows
// first and then the oldest live one, so it never grows past maxKeys and
// a key still counting keeps its count.
func TestKeyLimiterBoundsItsTable(t *testing.T) {
	start := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	now := start
	l := newKeyLimiter(1, time.Minute, func() time.Time { return now })
	for i := range maxKeys - 1 {
		l.allow("old-" + strconv.Itoa(i))
	}
	now = start.Add(30 * time.Second)
	l.allow("live")
	// The first half expired; the table is full: the new key makes room
	// by dropping every expired window and keeps the live one.
	now = start.Add(61 * time.Second)
	if _, ok := l.allow("new"); !ok {
		t.Fatal("a new key refused")
	}
	if len(l.seen) != 2 {
		t.Fatalf("table holds %d keys after the expired ones went; want live and new", len(l.seen))
	}
	if _, ok := l.allow("live"); ok {
		t.Fatal("the live key's count was dropped")
	}

	// Nothing expired and the table full: the oldest live window goes.
	l = newKeyLimiter(1, time.Hour, func() time.Time { return now })
	for i := range maxKeys {
		now = now.Add(time.Millisecond)
		l.allow("k-" + strconv.Itoa(i))
	}
	l.allow("one-more")
	if len(l.seen) != maxKeys {
		t.Fatalf("table holds %d keys; want it bounded at %d", len(l.seen), maxKeys)
	}
	if _, ok := l.seen["k-0"]; ok {
		t.Fatal("the oldest window stayed")
	}
	if _, ok := l.allow("k-1"); ok {
		t.Fatal("a younger window was dropped instead of the oldest")
	}
}
