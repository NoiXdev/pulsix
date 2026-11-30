package devicenotify

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestDecide(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	recent, old := now.Add(-time.Minute), now.Add(-BatchInterval)
	for name, tc := range map[string]struct {
		st                   State
		waiting, unannounced int
		want                 action
	}{
		"nothing waits":              {State{}, 0, 0, doNothing},
		"first device":               {State{}, 1, 1, doAnnounce},
		"more within the batch":      {State{Open: true, AnnouncedAt: &recent}, 3, 1, doNothing},
		"more after the batch":       {State{Open: true, AnnouncedAt: &old}, 3, 1, doAnnounce},
		"all counted, still waiting": {State{Open: true, AnnouncedAt: &old}, 3, 0, doNothing},
		"list empty again":           {State{Open: true, AnnouncedAt: &recent}, 0, 0, doClear},
		"empty, nothing open":        {State{AnnouncedAt: &recent}, 0, 0, doNothing},
		"new period after a clear":   {State{Seq: 2, AnnouncedAt: &recent}, 1, 1, doAnnounce},
	} {
		if got := decide(tc.st, tc.waiting, tc.unannounced, now); got != tc.want {
			t.Errorf("%s: decide = %v, want %v", name, got, tc.want)
		}
	}
}

type fakeSettings struct{ put *Input }

func (f *fakeSettings) GetSettings(context.Context, uuid.UUID) (Settings, error) {
	return Settings{}, nil
}
func (f *fakeSettings) PutSettings(_ context.Context, _ uuid.UUID, in Input) error {
	f.put = &in
	return nil
}

func TestSetSettingsValidates(t *testing.T) {
	store := &fakeSettings{}
	svc := NewService(store)
	ch := uuid.Must(uuid.NewV7())
	if _, err := svc.Set(context.Background(), uuid.Nil, Input{Channels: []uuid.UUID{ch, ch}}); err != nil {
		t.Fatal(err)
	}
	if len(store.put.Channels) != 1 {
		t.Fatalf("stored %v, want one channel", store.put.Channels)
	}
	if _, err := svc.Set(context.Background(), uuid.Nil, Input{Channels: []uuid.UUID{uuid.Nil}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty channel id = %v", err)
	}
	many := make([]uuid.UUID, 21)
	for i := range many {
		many[i] = uuid.Must(uuid.NewV7())
	}
	if _, err := svc.Set(context.Background(), uuid.Nil, Input{Channels: many}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("too many channels = %v", err)
	}
}
