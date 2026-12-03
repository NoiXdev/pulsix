package app

import (
	"testing"
	"time"
)

// TestTickAndClockOptionsSetTheirSeam: each test seam lands in its own
// field of buildOptions and nowhere else, so an end-to-end test that
// shortens the follow-up starter does not also change the settle ticker.
func TestTickAndClockOptionsSetTheirSeam(t *testing.T) {
	fixed := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		opt   Option
		check func(o buildOptions) bool
	}{
		{"chain tick", WithChainTick(3 * time.Second), func(o buildOptions) bool {
			return o.chainTick == 3*time.Second && o.settleTick == 0 && o.triggerNow == nil
		}},
		{"settle tick", WithSettleTick(4 * time.Second), func(o buildOptions) bool {
			return o.settleTick == 4*time.Second && o.chainTick == 0 && o.triggerNow == nil
		}},
		{"trigger clock", WithTriggerClock(func() time.Time { return fixed }), func(o buildOptions) bool {
			return o.triggerNow != nil && o.triggerNow().Equal(fixed) && o.chainTick == 0 && o.settleTick == 0
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var o buildOptions
			tc.opt(&o)
			if !tc.check(o) {
				t.Fatalf("options after %s = %+v", tc.name, o)
			}
		})
	}
}
