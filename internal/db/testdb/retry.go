package testdb

import (
	"context"
	"fmt"
	"strings"
	"time"
)

const (
	startAttempts = 3
	startBackoff  = 2 * time.Second

	// portWait bounds how long start waits for the database port to show
	// in the container's port map, polling every portPoll.
	portWait = 30 * time.Second
	portPoll = 250 * time.Millisecond
	// describeWait bounds the state lookup that goes into the error.
	describeWait = 5 * time.Second
)

// isReaperRemoving reports the testcontainers reaper's transient state: the
// shared reaper container was being torn down as another package started
// (backlog 3.73).
func isReaperRemoving(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "wait for reaper") && strings.Contains(msg, `unexpected container status "removing"`)
}

// startWithRetry runs start up to startAttempts times while it fails with the
// reaper's transient state, sleeping and logging between attempts. Any other
// error is returned at once.
func startWithRetry(start func() error, sleep func(time.Duration), logf func(string, ...any)) error {
	var err error
	for attempt := 1; attempt <= startAttempts; attempt++ {
		if err = start(); err == nil || !isReaperRemoving(err) {
			return err
		}
		if attempt < startAttempts {
			logf("testdb: reaper is being removed (attempt %d of %d), retrying: %v", attempt, startAttempts, err)
			sleep(startBackoff * time.Duration(attempt))
		}
	}
	return err
}

// isPortNotMapped reports a running container whose port map does not carry
// the database port: testcontainers reads the map from a fresh inspect and
// says `port "5432/tcp" not found`. Seen on Docker Desktop under full-suite
// load right after the container was ready (backlog 3.169).
func isPortNotMapped(err error) bool {
	return err != nil && strings.Contains(err.Error(), `port "5432/tcp" not found`)
}

// waitForMappedPort calls read (the container's connection string) until it
// no longer fails for the missing database port, polling every poll for at
// most wait. Any other error is returned at once. On every miss describe
// reports the container's state, under its own describeWait deadline so a
// daemon that stops answering cannot hang start: a container that is not
// running has no port map and never will, so that fails at once. When the
// port never appears, the error keeps the port message and adds the wait
// and the state, also when the wait runs out inside a read (the read then
// fails with its own deadline, not the port).
func waitForMappedPort(ctx context.Context, read func(context.Context) (string, error), describe func(context.Context) (string, bool), wait, poll time.Duration) (string, error) {
	waitCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	var missed error // the last missing-port error
	var state string
	for {
		u, err := read(waitCtx)
		switch {
		case isPortNotMapped(err):
			missed = err
			var running bool
			if state, running = describeBounded(ctx, describe); !running {
				return "", fmt.Errorf("database port not mapped (container %s): %w", state, err)
			}
		case err != nil && missed != nil && waitCtx.Err() != nil:
			// The wait ran out inside a read: still the port that failed.
		default:
			return u, err
		}
		select {
		case <-waitCtx.Done():
			return "", fmt.Errorf("database port still not mapped after %v (container %s): %w", wait, state, missed)
		case <-time.After(poll):
		}
	}
}

// describeBounded runs describe under describeWait.
func describeBounded(ctx context.Context, describe func(context.Context) (string, bool)) (string, bool) {
	dctx, cancel := context.WithTimeout(ctx, describeWait)
	defer cancel()
	return describe(dctx)
}
