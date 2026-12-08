package testdb

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

var errReaper = fmt.Errorf("generic container: create container: wait for reaper: %w",
	errors.New(`unexpected container status "removing"`))

func TestStartWithRetryRetriesReaperRemoving(t *testing.T) {
	calls := 0
	var sleeps []time.Duration
	var logs int
	err := startWithRetry(func() error {
		calls++
		if calls < 3 {
			return errReaper
		}
		return nil
	}, func(d time.Duration) { sleeps = append(sleeps, d) }, func(string, ...any) { logs++ })
	if err != nil {
		t.Fatalf("expected success on the third attempt, got %v", err)
	}
	if calls != 3 || logs != 2 {
		t.Errorf("calls=%d logs=%d, want 3, 2", calls, logs)
	}
	// The backoff grows: 2 s after the first attempt, 4 s after the second.
	if want := []time.Duration{2 * time.Second, 4 * time.Second}; !slices.Equal(sleeps, want) {
		t.Errorf("sleeps = %v, want %v", sleeps, want)
	}
}

func TestStartWithRetryGivesUpAfterThreeAttempts(t *testing.T) {
	calls := 0
	var sleeps []time.Duration
	err := startWithRetry(func() error { calls++; return errReaper },
		func(d time.Duration) { sleeps = append(sleeps, d) }, func(string, ...any) {})
	if !errors.Is(err, errReaper) {
		t.Fatalf("err = %v, want the reaper error after exhausting attempts", err)
	}
	if calls != 3 {
		t.Errorf("calls=%d, want 3", calls)
	}
	// No sleep after the last attempt: the error is returned at once.
	if want := []time.Duration{2 * time.Second, 4 * time.Second}; !slices.Equal(sleeps, want) {
		t.Errorf("sleeps = %v, want %v", sleeps, want)
	}
}

func TestStartWithRetryFailsAtOnceOnOtherErrors(t *testing.T) {
	calls := 0
	boom := errors.New("pull access denied")
	err := startWithRetry(func() error { calls++; return boom },
		func(time.Duration) { t.Error("must not back off") }, func(string, ...any) {})
	if !errors.Is(err, boom) || calls != 1 {
		t.Errorf("err=%v calls=%d, want boom after 1 call", err, calls)
	}
}

func TestIsReaperRemoving(t *testing.T) {
	if !isReaperRemoving(errReaper) {
		t.Error("reaper removing error not recognised")
	}
	if isReaperRemoving(errors.New("wait for reaper: connection refused")) {
		t.Error("other reaper errors must not retry")
	}
	if isReaperRemoving(nil) {
		t.Error("nil must not retry")
	}
}

// errNotMapped is what the container's ConnectionString returns while the
// database port is missing from the container's port map (backlog 3.169).
var errNotMapped = errors.New(`port "5432/tcp" not found`)

func TestWaitForMappedPortWaitsForTheMapping(t *testing.T) {
	calls := 0
	got, err := waitForMappedPort(context.Background(), func(context.Context) (string, error) {
		calls++
		if calls < 3 {
			return "", errNotMapped
		}
		return "postgres://db", nil
	}, func(context.Context) (string, bool) { return "running, exit code 0", true }, time.Minute, time.Millisecond)
	if err != nil || got != "postgres://db" || calls != 3 {
		t.Fatalf("got %q, %v after %d reads; want the URL on the third", got, err, calls)
	}
}

func TestWaitForMappedPortKeepsTheErrorWhenThePortNeverAppears(t *testing.T) {
	calls := 0
	_, err := waitForMappedPort(context.Background(), func(context.Context) (string, error) {
		calls++
		return "", errNotMapped
	}, func(context.Context) (string, bool) { return "running, exit code 0", true }, 50*time.Millisecond, 5*time.Millisecond)
	if !errors.Is(err, errNotMapped) {
		t.Fatalf("err = %v, want the port error", err)
	}
	for _, want := range []string{`port "5432/tcp" not found`, "50ms", "running, exit code 0"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q, want it to name %q", err, want)
		}
	}
	if calls < 2 {
		t.Errorf("read %d times, want it polled until the wait ran out", calls)
	}
}

func TestWaitForMappedPortFailsAtOnceOnOtherErrors(t *testing.T) {
	calls := 0
	boom := errors.New("inspect: connection refused")
	_, err := waitForMappedPort(context.Background(), func(context.Context) (string, error) {
		calls++
		return "", boom
	}, func(context.Context) (string, bool) { t.Error("described on another error"); return "", true }, time.Minute, time.Millisecond)
	if !errors.Is(err, boom) || calls != 1 {
		t.Fatalf("err = %v after %d reads, want boom after 1", err, calls)
	}
}

// TestWaitForMappedPortKeepsTheErrorWhenTheWaitEndsInARead: the wait's
// deadline can fall while a read's inspect is in flight; the error is still
// the missing port's, not the inspect's "context deadline exceeded".
func TestWaitForMappedPortKeepsTheErrorWhenTheWaitEndsInARead(t *testing.T) {
	calls := 0
	_, err := waitForMappedPort(context.Background(), func(ctx context.Context) (string, error) {
		calls++
		if calls == 1 {
			return "", errNotMapped
		}
		<-ctx.Done() // an inspect that outlives the wait
		return "", fmt.Errorf("inspect: %w", ctx.Err())
	}, func(context.Context) (string, bool) { return "running, exit code 0", true }, 50*time.Millisecond, time.Millisecond)
	if !errors.Is(err, errNotMapped) || !strings.Contains(err.Error(), "still not mapped after 50ms (container running, exit code 0)") {
		t.Fatalf("err = %v, want the port error with the wait and the state", err)
	}
}

// TestWaitForMappedPortStopsAtADeadContainer: a container that is not
// running has no port map and never will; that fails at once with its
// state rather than after the whole wait.
func TestWaitForMappedPortStopsAtADeadContainer(t *testing.T) {
	calls := 0
	start := time.Now()
	_, err := waitForMappedPort(context.Background(), func(context.Context) (string, error) {
		calls++
		return "", errNotMapped
	}, func(context.Context) (string, bool) { return "exited, exit code 137", false }, time.Minute, time.Millisecond)
	if !errors.Is(err, errNotMapped) || !strings.Contains(err.Error(), "container exited, exit code 137") {
		t.Fatalf("err = %v, want the port error with the container's state", err)
	}
	if calls != 1 || time.Since(start) > 10*time.Second {
		t.Fatalf("read %d times in %v, want one read and no wait", calls, time.Since(start))
	}
}

// TestWaitForMappedPortBoundsTheStateLookup: describe gets a context of its
// own with a deadline, so a daemon that stops answering cannot hang start.
func TestWaitForMappedPortBoundsTheStateLookup(t *testing.T) {
	var deadline time.Time
	var ok bool
	_, _ = waitForMappedPort(context.Background(), func(context.Context) (string, error) {
		return "", errNotMapped
	}, func(ctx context.Context) (string, bool) {
		deadline, ok = ctx.Deadline()
		return "exited, exit code 1", false
	}, time.Minute, time.Millisecond)
	if !ok || time.Until(deadline) > describeWait {
		t.Fatalf("describe deadline = %v, %v; want one within %v", deadline, ok, describeWait)
	}
}

func TestIsPortNotMapped(t *testing.T) {
	if !isPortNotMapped(fmt.Errorf("endpoint: %w", errNotMapped)) {
		t.Error("the missing port not recognised")
	}
	if isPortNotMapped(errors.New(`port "8080/tcp" not found`)) || isPortNotMapped(errors.New("No such container: abc not found")) {
		t.Error("another not-found must not wait")
	}
	if isPortNotMapped(nil) {
		t.Error("nil must not wait")
	}
}
