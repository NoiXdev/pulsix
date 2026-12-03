package virt

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

// sweepStore is fakeStore with the sweep's reads and writes scripted.
type sweepStore struct {
	*fakeStore
	mu         sync.Mutex
	nodes      []SweepNode
	nodesErr   error
	panicNodes bool
	sweeps     int
	deleted    []uuid.UUID
	deleteErr  map[uuid.UUID]error
	orgs       []uuid.UUID
	orgsErr    error
	linkErr    error
}

func (s *sweepStore) SweepNodes(context.Context) ([]SweepNode, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweeps++
	if s.panicNodes {
		panic("sweep store exploded")
	}
	return s.nodes, s.nodesErr
}

func (s *sweepStore) sweepCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sweeps
}

func (s *sweepStore) DeleteNode(_ context.Context, _, host uuid.UUID, _ time.Time) (bool, error) {
	s.deleted = append(s.deleted, host)
	if err := s.deleteErr[host]; err != nil {
		return false, err
	}
	return true, nil
}

func (s *sweepStore) OrgsWithLinks(context.Context) ([]uuid.UUID, error) { return s.orgs, s.orgsErr }

func (s *sweepStore) LinkInputs(ctx context.Context, org uuid.UUID) ([]LinkGuest, []LinkHost, []HostLink, error) {
	if s.linkErr != nil {
		return nil, nil, nil, s.linkErr
	}
	return s.fakeStore.LinkInputs(ctx, org)
}

// hostChecks answers HostRunsCheck per host: true, false or an error.
type hostChecks map[uuid.UUID]any

func (h hostChecks) HostRunsPlugin(context.Context, uuid.UUID, uuid.UUID, string) (bool, error) {
	return false, nil
}

func (h hostChecks) HostRunsCheck(_ context.Context, _, host uuid.UUID, _, _ string) (bool, error) {
	switch v := h[host].(type) {
	case error:
		return false, v
	case bool:
		return v, nil
	}
	return false, nil
}

func TestSweepKeepsGoingPastFailuresAndReportsThemAll(t *testing.T) {
	org := uuid.New()
	failing, undeletable, gone, kept := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	now := time.Unix(1795773600, 0)
	st := &sweepStore{
		fakeStore: &fakeStore{},
		nodes: []SweepNode{
			{OrgID: org, HostID: failing, CheckKey: "pve", ReportedAt: now},
			{OrgID: org, HostID: undeletable, CheckKey: "pve", ReportedAt: now},
			{OrgID: org, HostID: gone, CheckKey: "pve", ReportedAt: now},
			{OrgID: org, HostID: kept, CheckKey: "pve", ReportedAt: now},
		},
		deleteErr: map[uuid.UUID]error{undeletable: errors.New("row locked")},
		orgs:      []uuid.UUID{org},
		linkErr:   errors.New("link inputs unavailable"),
	}
	plugins := hostChecks{failing: errors.New("resolver down"), undeletable: false, gone: false, kept: true}
	s := NewService(st, nil, plugins, nil, WithClock(func() time.Time { return now }))

	removed, err := s.Sweep(context.Background(), time.Hour)
	if removed != 1 {
		t.Fatalf("removed = %d, want 1 (only the node that was deleted)", removed)
	}
	for _, want := range []string{"resolve host " + failing.String(), "remove node " + undeletable.String(), "relink " + org.String()} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("Sweep() error = %v, want it to mention %q", err, want)
		}
	}
	if len(st.deleted) != 2 || st.deleted[0] != undeletable || st.deleted[1] != gone {
		t.Fatalf("delete attempts = %v, want the undeletable and the gone node only", st.deleted)
	}
}

func TestSweepStopsWhenItsReadsFail(t *testing.T) {
	t.Run("nodes", func(t *testing.T) {
		st := &sweepStore{fakeStore: &fakeStore{}, nodesErr: errors.New("db down")}
		removed, err := NewService(st, nil, nil, nil).Sweep(context.Background(), time.Hour)
		if removed != 0 || err == nil || !strings.Contains(err.Error(), "db down") {
			t.Fatalf("Sweep() = %d, %v; want 0 and the read error", removed, err)
		}
	})
	t.Run("organizations after a removal", func(t *testing.T) {
		org, host := uuid.New(), uuid.New()
		now := time.Unix(1795773600, 0)
		st := &sweepStore{
			fakeStore: &fakeStore{},
			nodes:     []SweepNode{{OrgID: org, HostID: host, ReportedAt: now.Add(-48 * time.Hour)}},
			orgsErr:   errors.New("orgs unreadable"),
		}
		removed, err := NewService(st, nil, nil, nil, WithClock(func() time.Time { return now })).Sweep(context.Background(), time.Hour)
		if removed != 1 || err == nil || !strings.Contains(err.Error(), "orgs unreadable") {
			t.Fatalf("Sweep() = %d, %v; want the stale node counted and the read error", removed, err)
		}
		if st.relinks != 0 {
			t.Fatalf("relinks = %d, want none without the organization list", st.relinks)
		}
	})
}

type fakeSweepLocker struct {
	locked   bool
	err      error
	unlocked int
}

func (l *fakeSweepLocker) TryLock(context.Context) (bool, error) { return l.locked, l.err }
func (l *fakeSweepLocker) Unlock(context.Context)                { l.unlocked++ }

func bufferLogger() (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	return slog.New(slog.NewTextHandler(&buf, nil)), &buf
}

func TestSweepLoopRound(t *testing.T) {
	stale := SweepNode{OrgID: uuid.New(), HostID: uuid.New(), ReportedAt: time.Now().Add(-48 * time.Hour)}
	tests := []struct {
		name       string
		store      *sweepStore
		locker     *fakeSweepLocker
		wantSweeps int
		wantUnlock int
		wantLog    string
	}{
		{name: "lock held elsewhere", store: &sweepStore{fakeStore: &fakeStore{}}, locker: &fakeSweepLocker{}, wantSweeps: 0},
		{name: "lock fails", store: &sweepStore{fakeStore: &fakeStore{}}, locker: &fakeSweepLocker{err: errors.New("no conn")}, wantLog: "acquire lock"},
		{name: "sweep under the lock", store: &sweepStore{fakeStore: &fakeStore{}, nodes: []SweepNode{stale}}, locker: &fakeSweepLocker{locked: true}, wantSweeps: 1, wantUnlock: 1, wantLog: "removed=1"},
		{name: "no locker", store: &sweepStore{fakeStore: &fakeStore{}}, wantSweeps: 1},
		{name: "sweep fails", store: &sweepStore{fakeStore: &fakeStore{}, nodesErr: errors.New("db down")}, locker: &fakeSweepLocker{locked: true}, wantSweeps: 1, wantUnlock: 1, wantLog: "virtualization sweep failed"},
		{name: "sweep panics", store: &sweepStore{fakeStore: &fakeStore{}, panicNodes: true}, locker: &fakeSweepLocker{locked: true}, wantSweeps: 1, wantUnlock: 1, wantLog: "virtualization sweep panicked"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			log, buf := bufferLogger()
			var locker SweepLocker
			if tt.locker != nil {
				locker = tt.locker
			}
			NewSweepLoop(NewService(tt.store, nil, nil, nil), locker, time.Hour, time.Minute, log).Round(context.Background())
			if got := tt.store.sweepCount(); got != tt.wantSweeps {
				t.Fatalf("sweeps = %d, want %d", got, tt.wantSweeps)
			}
			if tt.locker != nil && tt.locker.unlocked != tt.wantUnlock {
				t.Fatalf("unlocks = %d, want %d", tt.locker.unlocked, tt.wantUnlock)
			}
			if tt.wantLog != "" && !strings.Contains(buf.String(), tt.wantLog) {
				t.Fatalf("log = %q, want it to contain %q", buf.String(), tt.wantLog)
			}
			if tt.wantLog == "" && buf.Len() != 0 {
				t.Fatalf("log = %q, want nothing logged", buf.String())
			}
		})
	}
}

func TestNewSweepLoopDefaults(t *testing.T) {
	l := NewSweepLoop(NewService(&fakeStore{}, nil, nil, nil), nil, 0, 0, nil)
	if l.interval != SweepInterval || l.log == nil {
		t.Fatalf("loop = interval %v, log %v; want SweepInterval and the default logger", l.interval, l.log)
	}
}

func TestSweepLoopRunSweepsUntilCancelled(t *testing.T) {
	st := &sweepStore{fakeStore: &fakeStore{}}
	log, _ := bufferLogger()
	l := NewSweepLoop(NewService(st, nil, nil, nil), nil, time.Hour, time.Millisecond, log)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		l.Run(ctx)
		close(done)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for st.sweepCount() < 2 {
		if time.Now().After(deadline) {
			t.Fatal("Run swept fewer than twice in 10s")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}
