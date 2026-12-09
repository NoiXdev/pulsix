package requestnotify

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

// scanStore makes a scan's first claim fail, panic or pass, and counts
// the scans.
type scanStore struct {
	*fakeNotices
	mu    sync.Mutex
	scans int
	err   error
	panic bool
}

func (s *scanStore) ClaimToAnnounce(ctx context.Context, now time.Time, limit int) ([]Ref, error) {
	s.mu.Lock()
	s.scans++
	s.mu.Unlock()
	if s.panic {
		panic("scan bug")
	}
	if s.err != nil {
		return nil, s.err
	}
	return s.fakeNotices.ClaimToAnnounce(ctx, now, limit)
}

// lockedLog is a log sink the scan's goroutine and the test share.
type lockedLog struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// TestRunScansAtOnceAndStopsWithTheContext: Run scans before it waits on
// its interval (the default one when none is given), and an ended context
// stops it after that scan; the interval is never waited out.
func TestRunScansAtOnceAndStopsWithTheContext(t *testing.T) {
	w := newWorld()
	store := &scanStore{fakeNotices: w.store}
	n := NewNotifier(store, w.reqs, w.outbox, w.rotations, "https://pulsix.example/", func() time.Time { return w.now }, slog.New(slog.NewTextHandler(&lockedLog{}, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		n.Run(ctx, 0)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop with its context")
	}
	if store.scans != 1 {
		t.Fatalf("scans = %d; want one before stopping", store.scans)
	}
}

// TestTickSafelyLogsWhatAScanDid: a failing scan and a panicking one are
// logged and survived; a scan that fails because the manager stops is not
// logged.
func TestTickSafelyLogsWhatAScanDid(t *testing.T) {
	tests := []struct {
		name    string
		err     error
		panic   bool
		ended   bool
		wantLog string
	}{
		{name: "fails", err: errors.New("connection reset"), wantLog: "run request notification scan failed"},
		{name: "panics", panic: true, wantLog: "run request notification scan panicked"},
		{name: "fails while stopping", err: context.Canceled, ended: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld()
			logs := &lockedLog{}
			store := &scanStore{fakeNotices: w.store, err: tc.err, panic: tc.panic}
			n := NewNotifier(store, w.reqs, w.outbox, w.rotations, "https://pulsix.example/", func() time.Time { return w.now }, slog.New(slog.NewTextHandler(logs, nil)))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.ended {
				cancel()
			}
			n.tickSafely(ctx)
			out := logs.String()
			if tc.wantLog == "" {
				if out != "" {
					t.Fatalf("log = %q; want nothing", out)
				}
				return
			}
			if !strings.Contains(out, tc.wantLog) {
				t.Fatalf("log = %q; want %q", out, tc.wantLog)
			}
			if tc.err != nil && !strings.Contains(out, tc.err.Error()) {
				t.Fatalf("log = %q; want the cause", out)
			}
		})
	}
}
