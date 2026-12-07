package monitorsettings_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/monitorsettings"
)

// listingStore cancels its context on the first organization list, and
// panics instead when told to.
type listingStore struct {
	*fakePurgeStore
	cancel context.CancelFunc
	panics bool
}

func (s *listingStore) OrgsWithShorterRetention(ctx context.Context, maxDays int) ([]monitorsettings.OrgRetention, error) {
	if s.panics {
		panic("store exploded")
	}
	if s.cancel != nil {
		s.cancel()
	}
	return s.fakePurgeStore.OrgsWithShorterRetention(ctx, maxDays)
}

// TestPurgeRunAndRoundEdges: without a maximum Run does nothing; with one
// it runs a round on every tick until its context ends; a round that
// panics is logged with its stack instead of ending the loop; a list that
// fails because shutdown ended the round is not an error.
func TestPurgeRunAndRoundEdges(t *testing.T) {
	clock := &fakeClock{now: purgeNow}

	t.Run("no maximum", func(t *testing.T) {
		store := newFakePurgeStore(clock)
		monitorsettings.NewPurger(store, nil, 0, time.Millisecond, clock.Now, nil).Run(context.Background())
		if store.listMax != 0 {
			t.Fatal("a purger without a maximum listed organizations")
		}
	})

	t.Run("a tick runs a round", func(t *testing.T) {
		rctx, cancel := context.WithCancel(context.Background())
		store := &listingStore{fakePurgeStore: newFakePurgeStore(clock), cancel: cancel}
		done := make(chan struct{})
		go func() {
			monitorsettings.NewPurger(store, nil, 90, time.Millisecond, clock.Now, quietLog()).Run(rctx)
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("Run did not return after its round ended the context")
		}
		if store.listMax != 90 {
			t.Fatalf("the round listed with %d, want the maximum 90", store.listMax)
		}
	})

	t.Run("a panicking round", func(t *testing.T) {
		var log bytes.Buffer
		store := &listingStore{fakePurgeStore: newFakePurgeStore(clock), panics: true}
		res := monitorsettings.NewPurger(store, nil, 90, time.Hour, clock.Now, slog.New(slog.NewTextHandler(&log, nil))).Round(context.Background())
		if res != (monitorsettings.PurgeResult{}) || !strings.Contains(log.String(), "measurement retention purge panicked") {
			t.Fatalf("result %+v, log %q", res, log.String())
		}
	})

	t.Run("a list ended by shutdown", func(t *testing.T) {
		var log bytes.Buffer
		store := newFakePurgeStore(clock)
		store.listErr = errors.New("canceled")
		dead, cancel := context.WithCancel(context.Background())
		cancel()
		res := monitorsettings.NewPurger(store, nil, 90, time.Hour, clock.Now, slog.New(slog.NewTextHandler(&log, nil))).Round(dead)
		if res.Errors != 0 || log.Len() != 0 {
			t.Fatalf("result %+v, log %q; want a quiet stop", res, log.String())
		}
	})

	t.Run("a recheck ended by shutdown", func(t *testing.T) {
		store := newFakePurgeStore(clock)
		store.orgs = []monitorsettings.OrgRetention{{OrgID: uuid.New(), Days: 7}}
		rctx, cancel := context.WithCancel(context.Background())
		store.choiceErr = errors.New("canceled")
		cancel()
		p := monitorsettings.NewPurger(&listingStore{fakePurgeStore: store}, nil, 90, time.Hour, clock.Now, quietLog())
		if res := p.Round(rctx); res.Errors != 0 || res.Complete {
			t.Fatalf("result = %+v, want an incomplete round without errors", res)
		}
	})
}

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)) }
