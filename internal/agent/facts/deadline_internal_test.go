package facts

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestWithDeadlineGivesUp (fix round 1, M14): a probe that hangs returns
// an error at the timeout or when the context ends.
func TestWithDeadlineGivesUp(t *testing.T) {
	hang := make(chan struct{})
	defer close(hang)
	read := func() (string, error) { <-hang; return "late", nil }
	start := time.Now()
	if _, err := withDeadline(context.Background(), 50*time.Millisecond, read); !errors.Is(err, errWMITimeout) {
		t.Fatalf("err = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := withDeadline(ctx, time.Minute, read); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("waited for the probe")
	}
	if v, err := withDeadline(context.Background(), time.Second, func() (string, error) { return "u", nil }); v != "u" || err != nil {
		t.Fatalf("got %q, %v", v, err)
	}
}
