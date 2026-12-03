package oncall_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/oncall"
)

// TestStoreRefusals: renaming onto another rotation's name is
// ErrNameTaken, an exception for an unknown rotation is invalid input, an
// unknown rotation does not resolve, and no ids need no channel names.
func TestStoreRefusals(t *testing.T) {
	d := testdb.Open(t)
	ctx := context.Background()
	org := seedOrg(t, d)
	ch := seedChannel(t, d, org)
	s := oncall.NewSQLStore(d)
	now := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)
	in := func(name string) oncall.Input {
		return oncall.Input{Name: name, PeriodDays: 7, Anchor: now, Timezone: "UTC", Channels: []uuid.UUID{ch}}
	}
	if _, err := s.Create(ctx, org, uuid.New(), in("db"), now); err != nil {
		t.Fatal(err)
	}
	web, err := s.Create(ctx, org, uuid.New(), in("web"), now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(ctx, org, web.ID, web.Revision, in("db"), now); !errors.Is(err, oncall.ErrNameTaken) {
		t.Fatalf("Update(onto db) = %v, want ErrNameTaken", err)
	}
	if got, err := s.Get(ctx, org, web.ID); err != nil || got.Name != "web" {
		t.Fatalf("Get() = %+v, %v; want the old name kept", got, err)
	}

	_, err = s.CreateException(ctx, org, uuid.New(), uuid.New(), oncall.ExceptionInput{StartsAt: now, EndsAt: now.Add(time.Hour), ChannelID: ch}, now)
	if !errors.Is(err, oncall.ErrInvalidInput) {
		t.Fatalf("CreateException(unknown rotation) = %v, want ErrInvalidInput", err)
	}

	if names, err := s.ChannelNames(ctx, org, nil); err != nil || names == nil || len(names) != 0 {
		t.Fatalf("ChannelNames(none) = %v, %v; want an empty map", names, err)
	}

	tx, err := d.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, _, err := s.Resolve(ctx, tx, org, uuid.New()); !errors.Is(err, oncall.ErrNotFound) {
		t.Fatalf("Resolve(unknown) = %v, want ErrNotFound", err)
	}
}

// TestStoreSurfacesDatabaseFailures: every call hands a database failure
// back instead of an empty list or a silent success.
func TestStoreSurfacesDatabaseFailures(t *testing.T) {
	s := oncall.NewSQLStore(testdb.Open(t))
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	org, id := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	now := time.Now()
	in := oncall.Input{Name: "x", PeriodDays: 7, Anchor: now, Timezone: "UTC"}
	tests := []struct {
		name string
		want string // the store's own wrap prefix; "" where it returns the driver's error as is
		call func() error
	}{
		{"Create", "begin create rotation: ", func() error { _, err := s.Create(dead, org, id, in, now); return err }},
		{"Update", "begin update rotation: ", func() error { _, err := s.Update(dead, org, id, 1, in, now); return err }},
		{"Get", "get rotation: ", func() error { _, err := s.Get(dead, org, id); return err }},
		{"List", "list rotations: ", func() error { _, err := s.List(dead, org); return err }},
		{"Delete", "delete rotation: ", func() error { return s.Delete(dead, org, id) }},
		{"CreateException", "create exception: ", func() error {
			_, err := s.CreateException(dead, org, id, id, oncall.ExceptionInput{StartsAt: now, EndsAt: now, ChannelID: id}, now)
			return err
		}},
		{"ListExceptions", "list exceptions: ", func() error { _, err := s.ListExceptions(dead, org, id); return err }},
		{"DeleteException", "delete exception: ", func() error { return s.DeleteException(dead, org, id, id) }},
		{"ChannelNames", "list channel names: ", func() error { _, err := s.ChannelNames(dead, org, []uuid.UUID{id}); return err }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.call()
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tt.want) {
				t.Fatalf("error = %v, want one wrapping context.Canceled behind %q", err, tt.want)
			}
		})
	}
}
