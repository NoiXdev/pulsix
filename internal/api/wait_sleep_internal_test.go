package api

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestSleepFor: the production pause ends with the request, reporting why,
// or after its duration without an error.
func TestSleepFor(t *testing.T) {
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sleepFor(ended, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("pause on an ended request = %v, want context.Canceled", err)
	}
	if err := sleepFor(context.Background(), time.Millisecond); err != nil {
		t.Fatalf("a short pause = %v, want nil", err)
	}
}

// TestWaitForChangeEdges: without an injected pause the wait uses the
// production one, and a request that ends during it answers with the last
// read; a read that fails after a pause ends the wait with its error.
func TestWaitForChangeEdges(t *testing.T) {
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	reads := 0
	got, err := waitForChange(ended, Deps{}, 5, "", func() (int, string, error) {
		reads++
		return reads, "running", nil
	})
	if err != nil || got != 1 || reads != 1 {
		t.Fatalf("wait on an ended request = %d, %v after %d reads; want the first read", got, err, reads)
	}

	boom := errors.New("boom")
	clock := &fakeWaitClock{now: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)}
	reads = 0
	_, err = waitForChange(context.Background(), clock.deps(), 5, "", func() (int, string, error) {
		reads++
		if reads == 2 {
			return 0, "", boom
		}
		return reads, "running", nil
	})
	if !errors.Is(err, boom) || reads != 2 || clock.pauses != 1 {
		t.Fatalf("a failing second read = %v after %d reads and %d pauses; want the read's error after one pause", err, reads, clock.pauses)
	}
}
