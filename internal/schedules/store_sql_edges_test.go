package schedules_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/schedules"
	"github.com/noixdev/pulsix/internal/templates"
)

func cronSchedule(org, templateID uuid.UUID, name string) schedules.Schedule {
	return schedules.Schedule{ID: uuid.Must(uuid.NewV7()), OrgID: org, TemplateID: templateID, Name: name,
		Mode: schedules.ModeCron, Cron: "0 3 * * *", Timezone: "UTC", Guards: schedules.Guards{Overlap: schedules.OverlapSkip}}
}

// TestStoreEditRefusals: the store's own answers to edits the service
// maps to 404, 409 and 422.
func TestStoreEditRefusals(t *testing.T) {
	d := testdb.Open(t)
	org, templateID := seedTemplate(t, d, "sched-edges")
	st := schedules.NewSQLStore(d)
	scoped := db.WithOrgScope(ctx, org)

	a, err := st.Create(scoped, cronSchedule(org, templateID, "a"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.Create(scoped, cronSchedule(org, templateID, "b"))
	if err != nil {
		t.Fatal(err)
	}

	renamed := b
	renamed.Name = "a"
	if _, err := st.Update(scoped, renamed, b.Revision); !errors.Is(err, schedules.ErrNameTaken) {
		t.Fatalf("Update(onto a's name) = %v, want ErrNameTaken", err)
	}
	moved := b
	moved.TemplateID = uuid.Must(uuid.NewV7())
	if _, err := st.Update(scoped, moved, b.Revision); !errors.Is(err, schedules.ErrInvalidInput) {
		t.Fatalf("Update(unknown template) = %v, want ErrInvalidInput", err)
	}
	if _, err := st.Create(scoped, cronSchedule(org, uuid.Must(uuid.NewV7()), "c")); !errors.Is(err, schedules.ErrInvalidInput) {
		t.Fatalf("Create(unknown template) = %v, want ErrInvalidInput", err)
	}

	gone := cronSchedule(org, templateID, "gone")
	if _, err := st.Update(scoped, gone, 1); !errors.Is(err, schedules.ErrNotFound) {
		t.Fatalf("Update(unknown) = %v, want ErrNotFound", err)
	}
	if _, err := st.SetPausedAt(scoped, org, gone.ID, true, nil, 1); !errors.Is(err, schedules.ErrNotFound) {
		t.Fatalf("SetPausedAt(unknown) = %v, want ErrNotFound", err)
	}
	if _, err := st.ClearReasonAt(scoped, org, gone.ID, 1); !errors.Is(err, schedules.ErrNotFound) {
		t.Fatalf("ClearReasonAt(unknown) = %v, want ErrNotFound", err)
	}

	if list, err := st.ListOfTemplates(scoped, org, nil); err != nil || list != nil {
		t.Fatalf("ListOfTemplates(none) = %v, %v; want nil, nil", list, err)
	}

	if err := st.Delete(scoped, org, a.ID); err != nil {
		t.Fatalf("Delete() = %v", err)
	}
	if err := st.Delete(scoped, org, a.ID); !errors.Is(err, schedules.ErrNotFound) {
		t.Fatalf("Delete(again) = %v, want ErrNotFound", err)
	}

	// InTx joins the organization's write transaction: what fn wrote is
	// there afterwards, and an error from fn rolls it back.
	var created schedules.Schedule
	if err := st.InTx(ctx, org, func(ctx context.Context) error {
		created, err = st.Create(ctx, cronSchedule(org, templateID, "in-tx"))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Get(scoped, org, created.ID); err != nil {
		t.Fatalf("Get(created in InTx) = %v", err)
	}
	boom := errors.New("boom")
	var rolledBack schedules.Schedule
	if err := st.InTx(ctx, org, func(ctx context.Context) error {
		rolledBack, _ = st.Create(ctx, cronSchedule(org, templateID, "rolled-back"))
		return boom
	}); !errors.Is(err, boom) {
		t.Fatalf("InTx() = %v, want fn's error", err)
	}
	if _, err := st.Get(scoped, org, rolledBack.ID); !errors.Is(err, schedules.ErrNotFound) {
		t.Fatalf("Get(rolled back) = %v, want ErrNotFound", err)
	}
}

// TestStoreRefusesUnencodableExtraVars: a value that cannot be stored is
// refused before the write.
func TestStoreRefusesUnencodableExtraVars(t *testing.T) {
	d := testdb.Open(t)
	org, templateID := seedTemplate(t, d, "sched-encode")
	st := schedules.NewSQLStore(d)
	scoped := db.WithOrgScope(ctx, org)
	s := cronSchedule(org, templateID, "bad-vars")
	s.Overrides = templates.Overrides{ExtraVars: map[string]any{"ch": make(chan int)}}
	if _, err := st.Create(scoped, s); err == nil {
		t.Fatal("Create() error = nil, want an encoding error")
	}
	created, err := st.Create(scoped, cronSchedule(org, templateID, "good"))
	if err != nil {
		t.Fatal(err)
	}
	created.Overrides = s.Overrides
	if _, err := st.Update(scoped, created, created.Revision); err == nil {
		t.Fatal("Update() error = nil, want an encoding error")
	}
	if list, err := st.List(scoped, org, nil); err != nil || len(list) != 1 || list[0].Name != "good" {
		t.Fatalf("List() = %+v, %v; want only the good schedule, unchanged", list, err)
	}
}

// TestStoreSurfacesDatabaseFailures: every read and write hands a failure
// back instead of an empty list or a silent success.
func TestStoreSurfacesDatabaseFailures(t *testing.T) {
	st := schedules.NewSQLStore(testdb.Open(t))
	dead, cancel := context.WithCancel(ctx)
	cancel()
	org, id := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	s := cronSchedule(org, id, "x")
	now := time.Now()
	tests := []struct {
		name string
		want string // the store's own wrap prefix; "" where it returns the driver's error as is
		call func() error
	}{
		{"PauseForReview", "pause schedule for review: ", func() error { _, _, err := st.PauseForReview(dead, org, id); return err }},
		{"LockForReview", "lock schedule: ", func() error { _, err := st.LockForReview(dead, org, id); return err }},
		{"ClearReasonAt", "clear schedule paused reason: ", func() error { _, err := st.ClearReasonAt(dead, org, id, 1); return err }},
		{"ListOfTemplates", "list schedules of templates: ", func() error { _, err := st.ListOfTemplates(dead, org, []uuid.UUID{id}); return err }},
		{"Create", "create schedule: ", func() error { _, err := st.Create(dead, s); return err }},
		{"Get", "get schedule: ", func() error { _, err := st.Get(dead, org, id); return err }},
		{"List", "list schedules: ", func() error { _, err := st.List(dead, org, nil); return err }},
		{"Update", "update schedule: ", func() error { _, err := st.Update(dead, s, 1); return err }},
		{"SetPaused", "set schedule paused: ", func() error { _, err := st.SetPaused(dead, org, id, true, nil); return err }},
		{"SetPausedAt", "set schedule paused: ", func() error { _, err := st.SetPausedAt(dead, org, id, true, nil, 1); return err }},
		{"GetByName", "get schedule by name: ", func() error { _, err := st.GetByName(dead, org, "x"); return err }},
		{"PauseAll", "pause all schedules: ", func() error { _, err := st.PauseAll(dead, org); return err }},
		{"Delete", "delete schedule: ", func() error { return st.Delete(dead, org, id) }},
		{"RecordRun", "record schedule run: ", func() error {
			return st.RecordRun(dead, schedules.Run{ID: id, OrgID: org, ScheduleID: id, DueAt: now, DecidedAt: now, Outcome: schedules.OutcomeMissed})
		}},
		{"TrimRuns", "trim schedule runs: ", func() error { return st.TrimRuns(dead, org, id, 10) }},
		{"Runs", "list schedule runs: ", func() error { _, err := st.Runs(dead, org, id, 10); return err }},
		{"LatestRuns", "latest schedule runs: ", func() error { _, err := st.LatestRuns(dead, org); return err }},
		{"RunsBetween", "list schedule runs between: ", func() error { _, err := st.RunsBetween(dead, org, now, now); return err }},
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
