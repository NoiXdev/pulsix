package clock_test

import (
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/clock"
)

func mustPanic(t *testing.T, want string, fn func()) {
	t.Helper()
	defer func() {
		if r := recover(); r != want {
			t.Fatalf("panic = %v, want %q", r, want)
		}
	}()
	fn()
}

func TestCheckedPassesTheTimeThrough(t *testing.T) {
	at := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	if got := clock.Checked("svc", func() time.Time { return at })(); !got.Equal(at) {
		t.Fatalf("Checked() = %v, want %v", got, at)
	}
}

func TestCheckedIsLoudAboutANilClock(t *testing.T) {
	mustPanic(t, "svc: nil clock", func() { clock.Checked("svc", nil) })
}

func TestCheckedIsLoudAboutTheZeroTime(t *testing.T) {
	now := clock.Checked("svc", func() time.Time { return time.Time{} })
	mustPanic(t, "svc: the clock returned the zero time", func() { now() })
}
