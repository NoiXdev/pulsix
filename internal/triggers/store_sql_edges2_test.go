package triggers_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/triggers"
)

// TestStoreReviewStepsOfAnUnknownTrigger: enabling or clearing the reason
// of a trigger that is gone is not found, not a revision mismatch.
func TestStoreReviewStepsOfAnUnknownTrigger(t *testing.T) {
	d := testdb.Open(t)
	org, _ := seedTemplate(t, d, "trig-store-unknown")
	st := triggers.NewSQLStore(d)
	scoped := db.WithOrgScope(ctx, org)
	missing := uuid.Must(uuid.NewV7())
	if _, err := st.EnableAt(scoped, org, missing, 1); !errors.Is(err, triggers.ErrNotFound) {
		t.Fatalf("EnableAt = %v, want ErrNotFound", err)
	}
	if _, err := st.ClearReasonAt(scoped, org, missing, 1); !errors.Is(err, triggers.ErrNotFound) {
		t.Fatalf("ClearReasonAt = %v, want ErrNotFound", err)
	}
}

// TestStoreRefusesWritesItCannotKeep: a trigger whose template is not the
// organization's is invalid input; renaming onto another trigger's name
// is ErrNameTaken.
func TestStoreRefusesWritesItCannotKeep(t *testing.T) {
	d := testdb.Open(t)
	org, tmpl := seedTemplate(t, d, "trig-store-refuse")
	st := triggers.NewSQLStore(d)
	scoped := db.WithOrgScope(ctx, org)
	stranger := uuid.Must(uuid.NewV7())
	bad := storedTrigger(org, stranger, triggers.DefaultRateLimit())
	if _, err := st.Create(scoped, bad, []byte("x")); !errors.Is(err, triggers.ErrInvalidInput) {
		t.Fatalf("Create with a foreign template = %v, want ErrInvalidInput", err)
	}
	a, err := st.Create(scoped, storedTrigger(org, tmpl, triggers.DefaultRateLimit()), []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.Create(scoped, storedTrigger(org, tmpl, triggers.DefaultRateLimit()), []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	b.Name = a.Name
	if _, err := st.Update(scoped, b, b.Revision); !errors.Is(err, triggers.ErrNameTaken) {
		t.Fatalf("rename onto another = %v, want ErrNameTaken", err)
	}
}

// TestStoreRefusesStoredTriggersItCannotRead: a trigger whose mapping or
// rate limit no longer decodes fails every read naming the column.
func TestStoreRefusesStoredTriggersItCannotRead(t *testing.T) {
	d := testdb.Open(t)
	org, tmpl := seedTemplate(t, d, "trig-store-corrupt")
	st := triggers.NewSQLStore(d)
	scoped := db.WithOrgScope(ctx, org)
	tr, err := st.Create(scoped, storedTrigger(org, tmpl, triggers.DefaultRateLimit()), []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	for column, want := range map[string]string{"mapping": "decode trigger mapping: ", "rate_limit": "decode trigger rate limit: "} {
		t.Run(column, func(t *testing.T) {
			if _, err := d.Pool().Exec(ctx, `UPDATE job_triggers SET `+column+` = '[1]'::jsonb WHERE id = $1`, tr.ID); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if _, err := d.Pool().Exec(ctx, `UPDATE job_triggers SET mapping = '{}'::jsonb, rate_limit = '{"count":10,"per":"1m"}'::jsonb WHERE id = $1`, tr.ID); err != nil {
					t.Fatal(err)
				}
			}()
			for name, call := range map[string]func() error{
				"Get":           func() error { _, err := st.Get(scoped, org, tr.ID); return err },
				"List":          func() error { _, err := st.List(scoped, org, triggers.ListFilter{TemplateID: &tmpl}); return err },
				"ListForReview": func() error { _, err := st.ListForReview(scoped, org, []uuid.UUID{tmpl}, nil); return err },
				"Update":        func() error { _, err := st.Update(scoped, tr, tr.Revision); return err },
			} {
				if err := call(); err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("%s = %v, want %q", name, err, want)
				}
			}
		})
	}
}

// TestStoreTokenAndDeliverySteps: a failing bucket read after a refused
// token and a failing trim after a recorded delivery are named
// (testdb.QueryFailer).
func TestStoreTokenAndDeliverySteps(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	org, tmpl := seedTemplate(t, d, "trig-store-steps")
	st := triggers.NewSQLStore(d)
	scoped := db.WithOrgScope(ctx, org)
	tr, err := st.Create(scoped, storedTrigger(org, tmpl, triggers.RateLimit{Count: 1, Per: "1h"}), []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if ok, _, err := st.TakeToken(ctx, org, tr.ID, tr.RateLimit, now); err != nil || !ok {
		t.Fatalf("first token = %v, %v", ok, err)
	}
	failer.Fail("GetTriggerBucket", 1)
	_, _, err = st.TakeToken(ctx, org, tr.ID, tr.RateLimit, now)
	failer.Reset()
	if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "read trigger bucket: ") {
		t.Fatalf("bucket read = %v", err)
	}
	failer.Fail("TrimTriggerDeliveries", 1)
	err = st.RecordDelivery(ctx, triggers.Delivery{ID: uuid.Must(uuid.NewV7()), OrgID: org, TriggerID: tr.ID, At: now, Outcome: triggers.OutcomeTriggered})
	failer.Reset()
	if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "trim deliveries: ") {
		t.Fatalf("trim = %v", err)
	}
}
