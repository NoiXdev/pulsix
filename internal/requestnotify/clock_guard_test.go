package requestnotify

import (
	"context"
	"testing"
	"time"
)

// TestNotifierIsLoudAboutAZeroClock: the notifier's clock judges expiry and
// settle in its claims, so a clock that returns the zero time panics
// instead of making every expired request look live (backlog 2.165 fix
// round 1, clock.Checked).
func TestNotifierIsLoudAboutAZeroClock(t *testing.T) {
	n := NewNotifier(&fakeNotices{}, nil, nil, nil, "", func() time.Time { return time.Time{} }, nil)
	defer func() {
		if r := recover(); r != "requestnotify: the clock returned the zero time" {
			t.Fatalf("Tick with a zero clock: panic %v", r)
		}
	}()
	_ = n.Tick(context.Background())
}
