package triggers_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/triggers"
)

// scriptedPending is a PendingStore whose ProcessDue answers per call: an
// error, a panic, or an empty batch. The settle ticker uses nothing else.
type scriptedPending struct {
	triggers.PendingStore
	mu    sync.Mutex
	calls int
	steps []string
}

func (p *scriptedPending) ProcessDue(context.Context, time.Time, int, triggers.FireFunc) (int, error) {
	p.mu.Lock()
	i := p.calls
	p.calls++
	p.mu.Unlock()
	if i < len(p.steps) {
		switch p.steps[i] {
		case "panic":
			panic("pending store exploded")
		case "error":
			return 0, errors.New("pending rows unreadable")
		}
	}
	return 0, nil
}

func (p *scriptedPending) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func TestSettleTickWithoutAPendingStoreDoesNothing(t *testing.T) {
	n, err := triggers.NewSettleTicker(triggers.NewService(triggers.Deps{}), time.Second, nil, nil).Tick(context.Background())
	if n != 0 || err != nil {
		t.Fatalf("Tick() = %d, %v; want 0, nil", n, err)
	}
}

// TestSettleTickerLogsFailuresAndPanics: a failing tick and a panicking
// one are logged and the loop goes on, with the default sleep waiting the
// tick between rounds, until the context ends.
func TestSettleTickerLogsFailuresAndPanics(t *testing.T) {
	pending := &scriptedPending{steps: []string{"error", "panic"}}
	var mu sync.Mutex
	var logged bytes.Buffer
	log := slog.New(slog.NewTextHandler(writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return logged.Write(p)
	}), nil))
	tk := triggers.NewSettleTicker(triggers.NewService(triggers.Deps{Pending: pending}), time.Millisecond, nil, log)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		tk.Run(ctx)
		close(done)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for pending.count() < 3 {
		if time.Now().After(deadline) {
			t.Fatal("the settle ticker ticked fewer than three times in 10s")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	mu.Lock()
	defer mu.Unlock()
	for _, want := range []string{"settle tick failed", "pending rows unreadable", "settle tick panicked", "pending store exploded"} {
		if !strings.Contains(logged.String(), want) {
			t.Fatalf("log = %q, want %q", logged.String(), want)
		}
	}
}

type writerFunc func([]byte) (int, error)

func (w writerFunc) Write(p []byte) (int, error) { return w(p) }
