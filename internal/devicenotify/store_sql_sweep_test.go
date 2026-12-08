package devicenotify_test

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/alertroutes"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/devicenotify"
	"github.com/noixdev/pulsix/internal/notify"
)

// TestStoreSurvivesADatabaseFailureAtEveryStep fails each statement of the
// device notification store's flow in turn (testdb.QueryFailer.Sweep): a
// first setting that reaches someone is saved (so the waiting devices are
// counted anew), read back, and a pass locks the state and counts the
// waiting devices. Each run is a fresh organization. Every failed
// statement fails its call with the cause, and a failed save stores
// nothing: the setting reaches nobody afterwards.
func TestStoreSurvivesADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	store := devicenotify.NewSQLStore(d)
	n := 0
	var org uuid.UUID
	var saved bool
	steps := failer.Sweep(t, func() func() error {
		n++
		saved = false
		o, err := gen.New(d.Pool()).CreateOrganization(bg, gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: "dn-sweep-" + strconv.Itoa(n), Name: "Sweep"})
		if err != nil {
			t.Fatal(err)
		}
		org = o.ID
		ctx := db.WithOrgScope(bg, org)
		cfg, _ := json.Marshal(notify.EmailConfig{Recipients: []string{"ops@example.test"}})
		ch, err := notify.NewSQLStore(d).CreateChannel(ctx, notify.Channel{ID: uuid.Must(uuid.NewV7()), OrgID: org, Kind: notify.KindEmail, Name: "alpha", Enabled: true, Config: cfg})
		if err != nil {
			t.Fatal(err)
		}
		in := devicenotify.Input{Channels: []uuid.UUID{ch.ID}, Window: &alertroutes.Window{Cron: "0 7 * * 1-5", Duration: 10 * time.Hour, Timezone: "UTC"}}
		return func() error {
			if err := store.PutSettings(ctx, org, in); err != nil {
				return err
			}
			saved = true
			s, err := store.GetSettings(ctx, org)
			if err != nil {
				return err
			}
			if len(s.Channels) != 1 || s.Channels[0].ID != ch.ID || s.Window == nil || s.Window.Duration != 10*time.Hour {
				return errors.New("the stored setting reads back otherwise")
			}
			return store.InOrgTx(context.Background(), org, func(tx pgx.Tx) error {
				if _, _, err := store.LockState(context.Background(), tx, org); err != nil {
					return err
				}
				_, _, err := store.Counts(context.Background(), tx, org)
				return err
			})
		}
	}, func(step int, err error) {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("step %d failed (%.80s): %v does not carry the failure", step, failer.FailedSQL(), err)
		}
		if saved {
			return
		}
		s, gerr := store.GetSettings(db.WithOrgScope(bg, org), org)
		if gerr != nil || s.ReachesAnyone() {
			t.Errorf("step %d failed (%.80s) in the save, yet the setting reaches someone: %+v, %v", step, failer.FailedSQL(), s, gerr)
		}
	})
	if steps < 10 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
}
