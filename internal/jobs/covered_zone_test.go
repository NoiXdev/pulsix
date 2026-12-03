package jobs_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/jobs"
)

// coveredZoneFixture is a two-zone template whose first keyed enqueue
// created zone 1's job and failed at zone 2's, as an approval's enqueue
// interrupted between two zones; then a host joined zone 1.
type coveredZoneFixture struct {
	svc          *jobs.Service
	store        *fakeStore
	org, tmpl    uuid.UUID
	zone1, zone2 uuid.UUID
	joined       uuid.UUID
}

func newCoveredZoneFixture(t *testing.T, req jobs.RunRequest, grow bool) coveredZoneFixture {
	t.Helper()
	f := coveredZoneFixture{store: newFakeStore(), org: uuid.Must(uuid.NewV7()), tmpl: uuid.Must(uuid.NewV7()),
		zone1: uuid.Must(uuid.NewV7()), zone2: uuid.Must(uuid.NewV7()), joined: uuid.Must(uuid.NewV7())}
	tmpl := &fakeTemplates{byID: map[uuid.UUID]jobs.TemplateRow{
		f.tmpl: {ID: f.tmpl, OrgID: f.org, Scope: json.RawMessage(`{"group_id":null,"host_ids":[]}`)},
	}}
	first := uuid.Must(uuid.NewV7())
	res := &fakeResolver{targets: []jobs.ZoneTargets{
		{ZoneID: f.zone1, HostIDs: []uuid.UUID{first}},
		{ZoneID: f.zone2, HostIDs: []uuid.UUID{uuid.Must(uuid.NewV7())}},
	}}
	f.svc = newService(f.store, &fakeQueue{}, tmpl, res, &fakeHosts{})
	f.store.failCreateForZone = f.zone2
	if _, err := f.svc.EnqueueRunWith(ctx, f.org, f.tmpl, req); err == nil {
		t.Fatal("first attempt: want the simulated zone 2 failure")
	}
	f.store.failCreateForZone = uuid.Nil
	if grow {
		res.targets[0].HostIDs = []uuid.UUID{first, f.joined}
	}
	return f
}

// TestEnqueueRunWithRefusesGrowthOfACoveredZone is backlog 2.142: a run
// request approved again after its enqueue failed partway replays the
// first attempt's jobs. A host that joined a zone one of them covers would
// never run there; the replay refuses the whole call, naming the zone and
// the host, and creates no job, not even for the zone nothing covers.
func TestEnqueueRunWithRefusesGrowthOfACoveredZone(t *testing.T) {
	actor := uuid.Must(uuid.NewV7())
	req := jobs.RunRequest{Trigger: jobs.TriggerManual, Actor: &actor, IdempotencyKey: "run-request:x", RefuseCoveredZoneGrowth: true}
	f := newCoveredZoneFixture(t, req, true)

	created, err := f.svc.EnqueueRunWith(ctx, f.org, f.tmpl, req)
	var grew *jobs.CoveredZoneGrowthError
	if !errors.As(err, &grew) || !errors.Is(err, jobs.ErrCoveredZoneGrew) {
		t.Fatalf("replay = %v, want a CoveredZoneGrowthError", err)
	}
	if len(grew.Zones) != 1 || grew.Zones[0].ZoneID != f.zone1 || !slices.Equal(grew.Zones[0].HostIDs, []uuid.UUID{f.joined}) {
		t.Fatalf("grown zones = %+v, want zone 1 with the joined host", grew.Zones)
	}
	if len(created) != 0 || len(f.store.jobs) != 1 {
		t.Fatalf("replay created %d, stored %d; want nothing new beyond zone 1's first job", len(created), len(f.store.jobs))
	}
}

// TestEnqueueRunWithScheduleReplayIgnoresGrowth: replays of schedules,
// webhooks and follow-ups do not opt in; they fill in the missing zone as
// before (backlog 2.142 is about run request approvals only).
func TestEnqueueRunWithScheduleReplayIgnoresGrowth(t *testing.T) {
	ref := uuid.Must(uuid.NewV7())
	req := jobs.RunRequest{Trigger: jobs.TriggerSchedule, TriggerRef: &ref, IdempotencyKey: "schedule:x"}
	f := newCoveredZoneFixture(t, req, true)

	created, err := f.svc.EnqueueRunWith(ctx, f.org, f.tmpl, req)
	if err != nil {
		t.Fatalf("replay = %v, want the missing zone filled in", err)
	}
	if len(created) != 2 || len(f.store.jobs) != 2 {
		t.Fatalf("replay returned %d, stored %d; want both zones", len(created), len(f.store.jobs))
	}
}

// TestEnqueueRunWithReplayWithoutGrowthFillsTheZone: a re-approval that
// adds no host to a covered zone behaves as before.
func TestEnqueueRunWithReplayWithoutGrowthFillsTheZone(t *testing.T) {
	actor := uuid.Must(uuid.NewV7())
	req := jobs.RunRequest{Trigger: jobs.TriggerManual, Actor: &actor, IdempotencyKey: "run-request:y", RefuseCoveredZoneGrowth: true}
	f := newCoveredZoneFixture(t, req, false)

	created, err := f.svc.EnqueueRunWith(ctx, f.org, f.tmpl, req)
	if err != nil {
		t.Fatalf("replay = %v, want the missing zone filled in", err)
	}
	if len(created) != 2 || len(f.store.jobs) != 2 {
		t.Fatalf("replay returned %d, stored %d; want both zones", len(created), len(f.store.jobs))
	}
}

// TestRetryReplayOfAnApprovedRetryRefusesGrowth: a retry an approved
// retry request keyed refuses a covered zone that grew on its replay, as
// a run request's run does (backlog 2.142).
func TestRetryReplayOfAnApprovedRetryRefusesGrowth(t *testing.T) {
	f := newChainFixture(t)
	orig := id7()
	f.store.jobs[orig] = storedJob{j: jobs.Job{
		ID: orig, OrgID: f.org, Kind: jobs.KindRun, Status: jobs.StatusFailed,
		TemplateID: &f.tpl, HostIDs: []uuid.UUID{f.h1, f.h2}, RunGroupID: id7(),
		Stats: map[string]any{jobs.StatsFailedHosts: []any{f.h1.String(), f.h2.String()}},
	}}
	group := id7()
	if _, err := f.svc.RetryFailedInto(ctx, f.org, orig, nil, "run-request:r", group, nil, jobs.ApprovedRun{}, nil); err != nil {
		t.Fatal(err)
	}
	f.res.targets = []jobs.ZoneTargets{{ZoneID: f.zone, HostIDs: []uuid.UUID{f.h1, f.h2, f.h3}}}
	_, err := f.svc.RetryFailedInto(ctx, f.org, orig, nil, "run-request:r", group, nil, jobs.ApprovedRun{}, nil)
	if !errors.Is(err, jobs.ErrCoveredZoneGrew) {
		t.Fatalf("replay of the approved retry = %v, want ErrCoveredZoneGrew", err)
	}
}

// TestCheckRunReplayRefusesGrowthWithoutWriting is review I1: the approval
// asks, before it records its decision, whether the replay would refuse;
// the question writes nothing (no job, no reservation of a new key).
func TestCheckRunReplayRefusesGrowthWithoutWriting(t *testing.T) {
	actor := uuid.Must(uuid.NewV7())
	req := jobs.RunRequest{Trigger: jobs.TriggerManual, Actor: &actor, IdempotencyKey: "run-request:c", RefuseCoveredZoneGrowth: true}
	f := newCoveredZoneFixture(t, req, true)
	if err := f.svc.CheckRunReplay(ctx, f.org, f.tmpl, req); !errors.Is(err, jobs.ErrCoveredZoneGrew) {
		t.Fatalf("check = %v, want ErrCoveredZoneGrew", err)
	}
	if len(f.store.jobs) != 1 {
		t.Fatalf("stored jobs after the check = %d, want the first attempt's one", len(f.store.jobs))
	}
	other := req
	other.IdempotencyKey = "run-request:never-enqueued"
	if err := f.svc.CheckRunReplay(ctx, f.org, f.tmpl, other); err != nil {
		t.Fatalf("check of a key nothing enqueued = %v, want nil", err)
	}
	if n := len(f.store.idempotency); n != 1 {
		t.Fatalf("reservations after the checks = %d, want the first attempt's one", n)
	}
	ok := newCoveredZoneFixture(t, req, false)
	if err := ok.svc.CheckRunReplay(ctx, ok.org, ok.tmpl, req); err != nil {
		t.Fatalf("check without growth = %v, want nil", err)
	}
}

// TestCheckRetryReplayRefusesGrowth: the same question for an approved
// retry request's keyed retry.
func TestCheckRetryReplayRefusesGrowth(t *testing.T) {
	f := newChainFixture(t)
	orig := id7()
	f.store.jobs[orig] = storedJob{j: jobs.Job{
		ID: orig, OrgID: f.org, Kind: jobs.KindRun, Status: jobs.StatusFailed,
		TemplateID: &f.tpl, HostIDs: []uuid.UUID{f.h1, f.h2}, RunGroupID: id7(),
		Stats: map[string]any{jobs.StatsFailedHosts: []any{f.h1.String(), f.h2.String()}},
	}}
	if err := f.svc.CheckRetryReplay(ctx, f.org, orig, "run-request:r"); err != nil {
		t.Fatalf("check before any attempt = %v, want nil", err)
	}
	if _, err := f.svc.RetryFailedInto(ctx, f.org, orig, nil, "run-request:r", id7(), nil, jobs.ApprovedRun{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.CheckRetryReplay(ctx, f.org, orig, "run-request:r"); err != nil {
		t.Fatalf("check without growth = %v, want nil", err)
	}
	f.res.targets = []jobs.ZoneTargets{{ZoneID: f.zone, HostIDs: []uuid.UUID{f.h1, f.h2, f.h3}}}
	if err := f.svc.CheckRetryReplay(ctx, f.org, orig, "run-request:r"); !errors.Is(err, jobs.ErrCoveredZoneGrew) {
		t.Fatalf("check with growth = %v, want ErrCoveredZoneGrew", err)
	}
}

// TestCoveredZoneGrowthErrorNamesZonesAndHosts: the refusal lists every
// grown zone with its new hosts, and reads as ErrCoveredZoneGrew.
func TestCoveredZoneGrowthErrorNamesZonesAndHosts(t *testing.T) {
	z1, z2 := uuid.MustParse("00000000-0000-7000-8000-0000000000a1"), uuid.MustParse("00000000-0000-7000-8000-0000000000a2")
	h1, h2, h3 := uuid.MustParse("00000000-0000-7000-8000-0000000000b1"), uuid.MustParse("00000000-0000-7000-8000-0000000000b2"), uuid.MustParse("00000000-0000-7000-8000-0000000000b3")
	err := error(&jobs.CoveredZoneGrowthError{Zones: []jobs.ZoneTargets{{ZoneID: z1, HostIDs: []uuid.UUID{h1, h2}}, {ZoneID: z2, HostIDs: []uuid.UUID{h3}}}})
	want := "hosts are not covered by the earlier attempt's run in their zone (zone " + z1.String() + ": " + h1.String() + ", " + h2.String() +
		"; zone " + z2.String() + ": " + h3.String() + ")"
	if err.Error() != want {
		t.Fatalf("Error() = %q\nwant      %q", err.Error(), want)
	}
	if !errors.Is(err, jobs.ErrCoveredZoneGrew) {
		t.Fatal("the refusal does not read as ErrCoveredZoneGrew")
	}
}

// replayStore fails the replay check's reads of the earlier attempt.
type replayStore struct {
	*fakeStore
	startedErr, listErr error
}

func (s *replayStore) StartedRunGroup(ctx context.Context, orgID uuid.UUID, key string) (*uuid.UUID, error) {
	if s.startedErr != nil {
		return nil, s.startedErr
	}
	return s.fakeStore.StartedRunGroup(ctx, orgID, key)
}

func (s *replayStore) ListJobs(ctx context.Context, orgID uuid.UUID, filter jobs.Filter, cursor string, limit int) ([]jobs.Job, string, error) {
	if s.listErr != nil {
		return nil, "", s.listErr
	}
	return s.fakeStore.ListJobs(ctx, orgID, filter, cursor, limit)
}

// TestCheckRunReplayAnswers: the check asks nothing of a request that did
// not opt in or carries no key, leaves a scope that no longer resolves to
// the enqueue, and reports a failing read of the earlier attempt with the
// read named.
func TestCheckRunReplayAnswers(t *testing.T) {
	actor := uuid.Must(uuid.NewV7())
	req := jobs.RunRequest{Trigger: jobs.TriggerManual, Actor: &actor, IdempotencyKey: "run-request:a", RefuseCoveredZoneGrowth: true}

	f := newCoveredZoneFixture(t, req, true)
	optOut := req
	optOut.RefuseCoveredZoneGrowth = false
	if err := f.svc.CheckRunReplay(ctx, f.org, f.tmpl, optOut); err != nil {
		t.Fatalf("a request that did not opt in = %v, want nil", err)
	}
	noKey := req
	noKey.IdempotencyKey = ""
	if err := f.svc.CheckRunReplay(ctx, f.org, f.tmpl, noKey); err != nil {
		t.Fatalf("a request without a key = %v, want nil", err)
	}
	if err := f.svc.CheckRunReplay(ctx, f.org, uuid.Must(uuid.NewV7()), req); err != nil {
		t.Fatalf("a template that is gone = %v, want nil (the enqueue reports it)", err)
	}
	if err := f.svc.CheckRetryReplay(ctx, f.org, uuid.Must(uuid.NewV7()), "run-request:a"); err != nil {
		t.Fatalf("a retry of an unknown run = %v, want nil (the retry reports it)", err)
	}

	boom := errors.New("connection reset")
	tests := []struct {
		name    string
		store   *replayStore
		wantMsg string
	}{
		{"the earlier attempt", &replayStore{fakeStore: f.store, startedErr: boom}, "look up the run's earlier attempt: "},
		{"the attempt's jobs", &replayStore{fakeStore: f.store, listErr: boom}, "list reserved run group: "},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := jobs.NewService(tc.store, &fakeQueue{}, &fakeTemplates{}, &fakeResolver{}, &fakeHosts{}, nil, fakeSealer{},
				func() time.Time { return time.Date(2026, 9, 14, 12, 0, 0, 0, time.UTC) }, rand.Reader)
			if err := svc.CheckRunReplay(ctx, f.org, f.tmpl, req); !errors.Is(err, boom) || !strings.HasPrefix(err.Error(), tc.wantMsg) {
				t.Fatalf("CheckRunReplay = %v; want %q… wrapping the store's error", err, tc.wantMsg)
			}
		})
	}
}
