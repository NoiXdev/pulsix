package statussubs

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/maintenance"
	"github.com/noixdev/pulsix/internal/statuspages"
)

// locker answers TryLock with ok and counts unlocks.
type locker struct {
	ok       bool
	unlocked int
}

func (l *locker) TryLock(context.Context) (bool, error) { return l.ok, nil }
func (l *locker) Unlock(context.Context)                { l.unlocked++ }

// panicStore panics on every call a round makes.
type panicStore struct{ RoundStore }

func (panicStore) PendingIncidentEvents(context.Context, time.Time, int) ([]IncidentEvent, error) {
	panic("the round ran without its lock")
}

// failingAnnouncements fails every read.
type failingAnnouncements struct{}

func (failingAnnouncements) Announcements(context.Context, uuid.UUID, uuid.UUID) ([]maintenance.Announcement, error) {
	return nil, errors.New("boom")
}

// emptyRoundStore has one subscribed page and nothing else.
type emptyRoundStore struct {
	cleaned int
}

func (*emptyRoundStore) SubscribedPages(context.Context) ([]SubscribedPage, error) {
	return []SubscribedPage{{PageKey: PageKey{OrgID: uuid.New(), PageID: uuid.New()}}}, nil
}
func (*emptyRoundStore) PendingIncidentEvents(context.Context, time.Time, int) ([]IncidentEvent, error) {
	return nil, nil
}
func (*emptyRoundStore) FanOutIncidentUpdate(context.Context, IncidentEvent, time.Duration) error {
	return nil
}
func (*emptyRoundStore) Announced(context.Context, uuid.UUID, uuid.UUID) (map[uuid.UUID]AnnouncedRecord, error) {
	return nil, nil
}
func (*emptyRoundStore) FanOutAnnouncement(context.Context, PageKey, AnnouncedRecord, string, time.Duration) error {
	return nil
}
func (s *emptyRoundStore) Cleanup(context.Context, time.Time, time.Time, time.Time) error {
	s.cleaned++
	return nil
}

// TestRoundNeedsItsLock (plan R11): without the lock a round does nothing;
// with it, one page's failing maintenance read leaves the rest of the
// round to run, and the lock is given back.
func TestRoundNeedsItsLock(t *testing.T) {
	l := &locker{}
	if err := NewRound(panicStore{}, failingAnnouncements{}, l, nil, nil).Tick(bg); err != nil {
		t.Fatal(err)
	}
	l.ok = true
	st := &emptyRoundStore{}
	if err := NewRound(st, failingAnnouncements{}, l, nil, nil).Tick(bg); err != nil || st.cleaned != 1 || l.unlocked != 1 {
		t.Fatalf("Tick = %v, cleaned %d, unlocked %d", err, st.cleaned, l.unlocked)
	}
	// A panicking round is recovered.
	l.ok = true
	NewRound(panicStore{}, failingAnnouncements{}, nil, nil, nil).tickSafely(bg)
}

// TestLoopsStopWithTheirContext: Run returns once its context ends.
func TestLoopsStopWithTheirContext(t *testing.T) {
	ctx, cancel := context.WithCancel(bg)
	cancel()
	done := make(chan struct{})
	go func() {
		NewRound(&emptyRoundStore{}, failingAnnouncements{}, nil, nil, nil).Run(ctx)
		NewDispatcher(nil, nil, nil, Keys{}, statuspages.Addresses{}, nil).Run(ctx, 0)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a loop kept running after its context ended")
	}
}

// failingMail fails Configured.
type failingMail struct{}

func (failingMail) Configured(context.Context) (bool, error) {
	return false, errors.New("sealed settings unreadable")
}

// TestAvailableReportsMailErrors: a settings read that fails is an error,
// not "not configured".
func TestAvailableReportsMailErrors(t *testing.T) {
	s := NewService(Deps{Mail: failingMail{}, Addresses: statuspages.Addresses{BaseURL: "https://s.example"}})
	if _, _, err := s.Available(bg); err == nil {
		t.Fatal("no error")
	}
	if got := scrub("plain", ""); got != "plain" {
		t.Fatal(got)
	}
	if (&UnavailableError{Reason: ReasonNoAddress}).Error() == "" {
		t.Fatal("empty error text")
	}
}
