package requestnotify

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alertroutes"
)

type fakeSettingsStore struct {
	put *Input
	err error
}

func (f *fakeSettingsStore) GetSettings(context.Context, uuid.UUID) (Settings, error) {
	if f.put == nil {
		return Settings{}, nil
	}
	out := Settings{Window: f.put.Window}
	for _, ch := range f.put.Channels {
		out.Channels = append(out.Channels, ChannelRef{ID: ch})
	}
	if f.put.RotationID != nil {
		out.Rotation = &RotationRef{ID: *f.put.RotationID}
	}
	return out, nil
}

func (f *fakeSettingsStore) PutSettings(_ context.Context, _ uuid.UUID, in Input) error {
	if f.err != nil {
		return f.err
	}
	f.put = &in
	return nil
}

func TestSetSettingsDeduplicatesAndStores(t *testing.T) {
	a, b, rot := uuid.New(), uuid.New(), uuid.New()
	store := &fakeSettingsStore{}
	win := &alertroutes.Window{Cron: "0 7 * * 1-5", Duration: 11 * time.Hour, Timezone: "Europe/Berlin"}
	got, err := NewService(store).Set(context.Background(), uuid.New(), Input{Channels: []uuid.UUID{a, b, a}, RotationID: &rot, Window: win})
	if err != nil {
		t.Fatal(err)
	}
	if len(store.put.Channels) != 2 || store.put.Channels[0] != a || store.put.Channels[1] != b {
		t.Errorf("stored channels %v, want a and b once", store.put.Channels)
	}
	if got.Rotation == nil || got.Rotation.ID != rot || got.Window == nil || got.Window.Cron != win.Cron {
		t.Errorf("returned %+v", got)
	}
}

func TestSetSettingsRefuses(t *testing.T) {
	nilID := uuid.Nil
	many := make([]uuid.UUID, MaxChannels+1)
	for i := range many {
		many[i] = uuid.New()
	}
	cases := []struct {
		name string
		in   Input
		want string
	}{
		{"too many channels", Input{Channels: many}, "at most 20 channels"},
		{"empty channel id", Input{Channels: []uuid.UUID{uuid.Nil}}, "a channel id is empty"},
		{"empty rotation id", Input{RotationID: &nilID}, "the rotation id is empty"},
		{"bad window", Input{Window: &alertroutes.Window{Cron: "0 7 * * *", Duration: 25 * time.Hour, Timezone: "UTC"}}, "window duration 25h0m0s exceeds"},
		{"bad timezone", Input{Window: &alertroutes.Window{Cron: "0 7 * * *", Duration: time.Hour, Timezone: "Nowhere/Else"}}, "unknown window timezone"},
	}
	for _, c := range cases {
		store := &fakeSettingsStore{}
		_, err := NewService(store).Set(context.Background(), uuid.New(), c.in)
		if !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "invalid input:") {
			t.Errorf("%s: %v, want ErrInvalidInput naming %q", c.name, err, c.want)
		}
		if store.put != nil {
			t.Errorf("%s: stored %+v", c.name, store.put)
		}
	}
}
