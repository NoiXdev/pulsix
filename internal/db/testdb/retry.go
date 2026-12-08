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
// most wait. Any other error is returned at once. When the port never
// appears, the error keeps the port message and adds the wait and the
// container's state from describe, so a dead container reads as one.
func waitForMappedPort(ctx context.Context, read func(context.Context) (string, error), describe func(context.Context) string, wait, poll time.Duration) (string, error) {
	waitCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	for {
		u, err := read(waitCtx)
		if !isPortNotMapped(err) {
			return u, err
		}
		select {
		case <-waitCtx.Done():
			return "", fmt.Errorf("database port still not mapped after %v (container %s): %w", wait, describe(ctx), err)
		case <-time.After(poll):
		}
	}
}
