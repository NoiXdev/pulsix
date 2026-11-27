package facts

import (
	"context"
	"errors"
	"time"
)

var errWMITimeout = errors.New("did not answer in time")

// withDeadline runs read on its own goroutine and gives up after timeout
// or when ctx ends, for a probe that cannot be cancelled (WMI). A read
// that never returns leaks its goroutine; the caller is not held.
func withDeadline(ctx context.Context, timeout time.Duration, read func() (string, error)) (string, error) {
	type result struct {
		v   string
		err error
	}
	ch := make(chan result, 1)
	go func() {
		v, err := read()
		ch <- result{v, err}
	}()
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case r := <-ch:
		return r.v, r.err
	case <-ctx.Done():
		return "", ctx.Err()
	case <-t.C:
		return "", errWMITimeout
	}
}
