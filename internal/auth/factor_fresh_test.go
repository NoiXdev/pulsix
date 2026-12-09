package auth_test

import (
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/auth"
)

// TestFactorFreshRefusesAProofFromTheFuture: a proof dated after now (a
// manager clock stepped back, or a second manager behind the one that
// stamped it) is fresh only within StepUpClockTolerance; beyond it the check
// fails closed instead of stretching the step-up window by the skew
// (backlog 2.165).
func TestFactorFreshRefusesAProofFromTheFuture(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		proof time.Duration // the proof's time relative to now
		fresh bool
	}{
		{"just proven", 0, true},
		{"within the window", -(auth.StepUpWindow - time.Second), true},
		{"window closed", -auth.StepUpWindow, false},
		{"slightly ahead, within the tolerance", auth.StepUpClockTolerance, true},
		{"ahead beyond the tolerance", auth.StepUpClockTolerance + time.Microsecond, false},
		{"minutes ahead", 10 * time.Minute, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			at := now.Add(tc.proof)
			if got := (auth.Principal{MFAAt: &at}).FactorFresh(now); got != tc.fresh {
				t.Fatalf("FactorFresh = %v, want %v", got, tc.fresh)
			}
		})
	}
	if (auth.Principal{}).FactorFresh(now) {
		t.Fatal("a session that never proved a factor is fresh")
	}
}
