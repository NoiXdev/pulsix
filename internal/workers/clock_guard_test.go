package workers_test

import (
	"testing"

	"github.com/noixdev/pulsix/internal/workers"
)

// TestWithClockRefusesANilClock: a clock judges expiries in queries, so a
// missing one is loud at injection rather than a zero time that makes
// every expired item look live (backlog 2.165 fix round 1, clock.Checked).
func TestWithClockRefusesANilClock(t *testing.T) {
	defer func() {
		if r := recover(); r != "workers: nil clock" {
			t.Fatalf("WithClock(nil): panic %v", r)
		}
	}()
	workers.WithClock(nil)
}
