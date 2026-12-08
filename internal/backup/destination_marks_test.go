package backup_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/backup"
)

// TestOnlyDestinationFailuresAreStorageUnavailable (backlog 2.159): what
// the destination returns (it cannot be built, its secret does not open,
// the probe or the listing fails) is ErrStorageUnavailable, with its text
// unchanged where the caller shows it as is (Test); a database failure
// while loading the stored settings is the manager's and never carries the
// mark, wherever in the flow it happens.
func TestOnlyDestinationFailuresAreStorageUnavailable(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("database gone")

	t.Run("settings do not load", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			loadOK int
			call   func(h *harness) error
		}{
			{"Test", 0, func(h *harness) error { return h.svc.Test(ctx, backup.DefaultSettings(), nil) }},
			{"List", 0, func(h *harness) error { _, err := h.svc.List(ctx); return err }},
			{"Destination", 0, func(h *harness) error { _, err := h.svc.Destination(ctx); return err }},
			{"Status", 0, func(h *harness) error { _, _, err := h.svc.Status(ctx); return err }},
			// Status reads the settings twice: for the schedule, then
			// through Destination.
			{"Status, second read", 1, func(h *harness) error { _, _, err := h.svc.Status(ctx); return err }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				h := newHarness(t)
				h.store.fail["LoadSetting"] = boom
				h.store.loadOK = tc.loadOK
				err := tc.call(h)
				if !errors.Is(err, boom) || errors.Is(err, backup.ErrStorageUnavailable) {
					t.Errorf("got %v, want the database error without ErrStorageUnavailable", err)
				}
			})
		}
	})

	t.Run("the destination fails", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			setup func(t *testing.T, h *harness)
			call  func(h *harness) error
			text  string
		}{
			{
				name:  "Test, the probe fails",
				setup: func(_ *testing.T, h *harness) { h.storage.putErr = errors.New("disk refused") },
				call:  func(h *harness) error { return h.svc.Test(ctx, backup.DefaultSettings(), nil) },
				text:  "probe storage: write: disk refused",
			},
			{
				name: "Test, the destination cannot be built",
				call: func(h *harness) error {
					in := s3Settings()
					in.S3.Bucket = "refused"
					return h.svc.Test(ctx, in, ptr("x"))
				},
				text: "backup destination: storage config refused",
			},
			{
				name: "Test, the stored secret does not open",
				setup: func(_ *testing.T, h *harness) {
					h.store.settings["backup"] = []byte(`{"destination":"s3","s3":{"bucket":"b","access_key":"a","secret_sealed":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=="},"time_of_day":"03:00","time_zone":"UTC"}`)
				},
				call: func(h *harness) error { return h.svc.Test(ctx, s3Settings(), nil) },
				text: "open the stored backup storage secret: it does not open with this master key",
			},
			{
				name:  "List, the listing fails",
				setup: func(_ *testing.T, h *harness) { h.storage.listErr = errors.New("listing refused") },
				call:  func(h *harness) error { _, err := h.svc.List(ctx); return err },
				text:  "backup: the backup destination is unavailable: listing refused",
			},
			{
				name: "Destination, the stored secret does not open",
				setup: func(_ *testing.T, h *harness) {
					h.store.settings["backup"] = []byte(`{"destination":"s3","s3":{"bucket":"b","access_key":"a","secret_sealed":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=="},"time_of_day":"03:00","time_zone":"UTC"}`)
				},
				call: func(h *harness) error { _, err := h.svc.Destination(ctx); return err },
				text: "open the stored backup storage secret: it does not open with this master key",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				h := newHarness(t)
				if tc.setup != nil {
					tc.setup(t, h)
				}
				err := tc.call(h)
				if !errors.Is(err, backup.ErrStorageUnavailable) {
					t.Errorf("got %v, want ErrStorageUnavailable", err)
				}
				if err != nil && err.Error() != tc.text {
					t.Errorf("text = %q, want %q", err.Error(), tc.text)
				}
				if err != nil && strings.Count(err.Error(), backup.ErrStorageUnavailable.Error()) > 1 {
					t.Errorf("text %q repeats the mark", err)
				}
			})
		}
	})
}
