package schedules

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/audit"
	"github.com/noixdev/pulsix/internal/cronexpr"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/inventory/schema"
	"github.com/noixdev/pulsix/internal/jobs"
	"github.com/noixdev/pulsix/internal/templates"
)

// Store persists schedules and their runs (org-scoped).
type Store interface {
	Create(ctx context.Context, s Schedule) (Schedule, error)
	Get(ctx context.Context, orgID, id uuid.UUID) (Schedule, error)
	List(ctx context.Context, orgID uuid.UUID, templateID *uuid.UUID) ([]Schedule, error)
	Update(ctx context.Context, s Schedule, revision int64) (Schedule, error)
	SetPaused(ctx context.Context, orgID, id uuid.UUID, paused bool, next *time.Time) (Schedule, error)
	// SetPausedAt is SetPaused guarded by revision (ErrRevisionMismatch).
	SetPausedAt(ctx context.Context, orgID, id uuid.UUID, paused bool, next *time.Time, revision int64) (Schedule, error)
	// GetByName reads the schedule of that name (ErrNotFound).
	GetByName(ctx context.Context, orgID uuid.UUID, name string) (Schedule, error)
	PauseAll(ctx context.Context, orgID uuid.UUID) (int, error)
	Delete(ctx context.Context, orgID, id uuid.UUID) error
	RecordRun(ctx context.Context, r Run) error
	// TrimRuns deletes every run of the schedule beyond the newest keep,
	// decided_at DESC — RunNow's own call to the retention policy the
	// ticker's write-back already applies to every decided run (backlog
	// 2.61).
	TrimRuns(ctx context.Context, orgID, scheduleID uuid.UUID, keep int) error
	Runs(ctx context.Context, orgID, scheduleID uuid.UUID, limit int) ([]Run, error)
	LatestRuns(ctx context.Context, orgID uuid.UUID) (map[uuid.UUID]Run, error)
	// RunsBetween lists the organization's decisions due in [from, to).
	RunsBetween(ctx context.Context, orgID uuid.UUID, from, to time.Time) ([]Run, error)
	// InTx runs fn in one write transaction every store on the same
	// database joins.
	InTx(ctx context.Context, orgID uuid.UUID, fn func(ctx context.Context) error) error
	// PauseForReview pauses a schedule with PausedForReview (an active
	// one, or one a person paused); ok is false (the schedule as it is)
	// when it was already paused for review.
	PauseForReview(ctx context.Context, orgID, id uuid.UUID) (Schedule, bool, error)
	// LockForReview reads the schedule with its row locked until the
	// transaction ends (ErrNotFound).
	LockForReview(ctx context.Context, orgID, id uuid.UUID) (Schedule, error)
	// ClearReasonAt clears the reason at revision and leaves the schedule
	// paused (ErrRevisionMismatch).
	ClearReasonAt(ctx context.Context, orgID, id uuid.UUID, revision int64) (Schedule, error)
	// ListOfTemplates lists the schedules that run any of templateIDs.
	ListOfTemplates(ctx context.Context, orgID uuid.UUID, templateIDs []uuid.UUID) ([]Schedule, error)
}

// Reviews is told when a person resumes a schedule an assistant's change
// paused for review (spec 2026-11-25 C2): its open review is closed as
// decided by that person, in the resume's transaction.
type Reviews interface {
	ScheduleResumed(ctx context.Context, orgID, scheduleID, by uuid.UUID) error
	// ScheduleDeleted closes the open review of a deleted schedule.
	ScheduleDeleted(ctx context.Context, orgID, scheduleID, by uuid.UUID) error
}

// TemplateChecker is the slice of templates.Service overrides need.
type TemplateChecker interface {
	ValidateOverrides(ctx context.Context, orgID, templateID uuid.UUID, in templates.Overrides, opt templates.OverrideOptions) (templates.Overrides, error)
	RevealOverrides(ctx context.Context, orgID, templateID uuid.UUID, stored templates.Overrides, aad []byte) (templates.Overrides, error)
}

// RunEnqueuer is the slice of jobs.Service a schedule fires through.
type RunEnqueuer interface {
	EnqueueRunWith(ctx context.Context, orgID, templateID uuid.UUID, req jobs.RunRequest) ([]jobs.Job, error)
	HasActiveRun(ctx context.Context, orgID, templateID uuid.UUID) (bool, error)
	// RunTargets lists the hosts a run of the template would target now
	// (the maintenance guard's question).
	RunTargets(ctx context.Context, orgID, templateID uuid.UUID) ([]uuid.UUID, error)
	// GroupSummaries summarises run groups for the digest and calendar.
	GroupSummaries(ctx context.Context, orgID uuid.UUID, groupIDs []uuid.UUID) (map[uuid.UUID]jobs.GroupSummary, error)
}

// Auditor records the scheduled runs themselves (actor schedule:<id>).
type Auditor interface {
	Record(ctx context.Context, e audit.Event) error
}

// Service manages schedules and decides due occurrences.
type Service struct {
	store Store
	tmpl  TemplateChecker
	runs  RunEnqueuer
	audit Auditor
	now   func() time.Time
	rand  io.Reader
	log   *slog.Logger

	// maint answers the maintenance guard (SetMaintenance). Nil fails a
	// schedule whose guard needs it closed: recorded as failed, never run.
	maint MaintenanceChecker

	// reviews closes the review of a schedule a person resumes
	// (SetReviews); nil closes nothing.
	reviews Reviews
}

// SetReviews wires what a person's resume of a schedule paused for review
// closes.
func (s *Service) SetReviews(r Reviews) { s.reviews = r }

// NewService wires the service; now and rand are injected for tests.
func NewService(store Store, tmpl TemplateChecker, runs RunEnqueuer, auditor Auditor, now func() time.Time, rand io.Reader, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{store: store, tmpl: tmpl, runs: runs, audit: auditor, now: now, rand: rand, log: log}
}

func (s *Service) newID() uuid.UUID {
	id, err := uuid.NewV7FromReader(s.rand)
	if err != nil {
		panic(err) //nolint:forbidigo // entropy failure is unrecoverable, like uuid.Must
	}
	return id
}

// Create validates and stores a new schedule; next_run_at is computed from now.
func (s *Service) Create(ctx context.Context, orgID, actor uuid.UUID, in Input) (Schedule, error) {
	return s.CreateAs(ctx, orgID, s.newID(), actor, in)
}

// CreateAs is Create under a given id: an approved schedule request
// creates the schedule under the id the request took when it was made.
func (s *Service) CreateAs(ctx context.Context, orgID, id, actor uuid.UUID, in Input) (Schedule, error) {
	sch, err := s.build(ctx, orgID, id, in, nil, untrustedParts{})
	if err != nil {
		return Schedule{}, err
	}
	sch.CreatedBy = &actor
	return s.store.Create(ctx, sch)
}

// Validate checks in as Create (id new) or Update (id of the schedule)
// would store it, the name's uniqueness included, and stores nothing: a
// schedule request is checked when it is made, not only at its approval.
func (s *Service) Validate(ctx context.Context, orgID, id uuid.UUID, in Input) error {
	var stored map[string]any
	var was untrustedParts
	cur, err := s.store.Get(ctx, orgID, id)
	switch {
	case err == nil:
		stored, was = cur.Overrides.ExtraVars, partsOf(cur)
	case !errors.Is(err, ErrNotFound):
		return err
	}
	sch, err := s.build(ctx, orgID, id, in, stored, was)
	if err != nil {
		return err
	}
	other, err := s.store.GetByName(ctx, orgID, sch.Name)
	switch {
	case errors.Is(err, ErrNotFound):
		return nil
	case err != nil:
		return err
	case other.ID != id:
		return ErrNameTaken
	}
	return nil
}

// Update replaces a schedule when revision is still current. A paused
// schedule stays paused (next_run_at stays NULL).
func (s *Service) Update(ctx context.Context, orgID, id uuid.UUID, revision int64, in Input) (Schedule, error) {
	cur, err := s.store.Get(ctx, orgID, id)
	if err != nil {
		return Schedule{}, err
	}
	if cur.Revision != revision {
		return Schedule{}, ErrRevisionMismatch
	}
	sch, err := s.build(ctx, orgID, id, in, cur.Overrides.ExtraVars, partsOf(cur))
	if err != nil {
		return Schedule{}, err
	}
	// paused, created_by and last_run_at are deliberately NOT carried
	// over: UpdateSchedule does not write those columns, and its
	// RETURNING * reads them back from the row. Copying them here was
	// dead against the database and only looked load-bearing because
	// the test fake echoed its input (backlog 2.68).
	if cur.Paused {
		sch.NextRunAt = nil
	}
	return s.store.Update(ctx, sch, revision)
}

// build validates in into the schedule to store. Each part of its
// overrides (limit, extra vars) is untrusted when in says so (an approved
// request) or, for an update, when the current part was (was) and the
// part is still set: a person's update cannot be told apart from the
// assistant's values it keeps. Untrusted parts pass checkUntrusted.
func (s *Service) build(ctx context.Context, orgID, id uuid.UUID, in Input, stored map[string]any, was untrustedParts) (Schedule, error) {
	name, err := normalizeName(in.Name)
	if err != nil {
		return Schedule{}, err
	}
	parts := untrustedParts{
		limit: (in.UntrustedLimit || was.limit) && in.Overrides.Limit != nil,
		vars:  (in.UntrustedExtraVars || was.vars) && len(in.Overrides.ExtraVars) > 0,
	}
	if err := checkUntrusted(in.Overrides, parts); err != nil {
		return Schedule{}, err
	}
	now := s.now()
	tt, err := compileTimetable(in.Mode, in.Cron, in.Simple, in.Timezone, now)
	if err != nil {
		return Schedule{}, err
	}
	guards, err := normalizeGuards(in.Guards)
	if err != nil {
		return Schedule{}, err
	}
	ov, err := s.tmpl.ValidateOverrides(ctx, orgID, in.TemplateID, in.Overrides, templates.OverrideOptions{SealAAD: AAD(orgID, id), Stored: stored})
	if err != nil {
		return Schedule{}, templateErr(err)
	}
	// From the clock as it is NOW, not the one taken at the top of this
	// function: compileTimetable and ValidateOverrides sit in between,
	// and the second reads the template and seals every secret
	// override. For a frequent schedule that stretch can cross an
	// occurrence, and then next_run_at is written already in the past
	// — the ticker picks it up at once and records a missed or
	// caught-up occurrence that an edit manufactured (backlog 2.61).
	// The timetable above still compiles against the earlier `now`,
	// which is what it is for: validating the expression, not placing
	// the next run.
	next := tt.expr.Next(s.now(), tt.loc)
	return Schedule{
		ID: id, OrgID: orgID, TemplateID: in.TemplateID, Name: name, Mode: in.Mode,
		Cron: tt.cron, Simple: tt.simple, Timezone: in.Timezone, Guards: guards,
		Overrides: ov, NextRunAt: &next, UntrustedLimit: parts.limit, UntrustedExtraVars: parts.vars,
	}, nil
}

// templateErr keeps schema problems (the API turns them into 422 details)
// and folds everything else the template side refuses into ErrInvalidInput.
func templateErr(err error) error {
	var ve *schema.ValidationError
	switch {
	case errors.As(err, &ve):
		return err
	case errors.Is(err, templates.ErrNotFound):
		return fmt.Errorf("%w: the job template does not exist", ErrInvalidInput)
	case errors.Is(err, templates.ErrInvalidInput):
		return fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	return err
}

func (s *Service) Get(ctx context.Context, orgID, id uuid.UUID) (Schedule, error) {
	return s.store.Get(ctx, orgID, id)
}

// List returns the org's schedules (optionally one template's) and the
// latest recorded run per schedule for the list's "Last" column.
func (s *Service) List(ctx context.Context, orgID uuid.UUID, templateID *uuid.UUID) ([]Schedule, map[uuid.UUID]Run, error) {
	list, err := s.store.List(ctx, orgID, templateID)
	if err != nil {
		return nil, nil, err
	}
	latest, err := s.store.LatestRuns(ctx, orgID)
	if err != nil {
		return nil, nil, err
	}
	return list, latest, nil
}

func (s *Service) Delete(ctx context.Context, orgID, id uuid.UUID) error {
	return s.DeleteBy(ctx, orgID, id, uuid.Nil)
}

// DeleteBy deletes the schedule as by and closes its open review in the
// same transaction (final review 4): nothing is left to resume, so the
// review does not wait on the approvals page.
func (s *Service) DeleteBy(ctx context.Context, orgID, id, by uuid.UUID) error {
	if s.reviews == nil {
		return s.store.Delete(ctx, orgID, id)
	}
	return s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.store.Delete(ctx, orgID, id); err != nil {
			return err
		}
		return s.reviews.ScheduleDeleted(ctx, orgID, id, by)
	})
}

// LockForReview reads the schedule with its row locked until the caller's
// transaction ends: an assistant's change decides pause or refresh on the
// row as committed (final review 3).
func (s *Service) LockForReview(ctx context.Context, orgID, id uuid.UUID) (Schedule, error) {
	return s.store.LockForReview(ctx, orgID, id)
}

// Pause stops the schedule; next_run_at is cleared.
func (s *Service) Pause(ctx context.Context, orgID, id uuid.UUID) (Schedule, error) {
	return s.store.SetPaused(ctx, orgID, id, true, nil)
}

// Resume restarts the schedule from now: a long pause never replays. A
// schedule that is not paused is left exactly as it is (backlog 2.61):
// recomputing next_run_at here unconditionally used to let a Resume call
// against an already-active schedule jump its next occurrence forward from
// now, silently skipping one that was already due but had not ticked yet —
// a real outcome, not a hypothetical one, since an idempotent retry of the
// same API call is exactly the kind of caller that resends Resume without
// checking whether the first attempt already landed.
//
// by is the person resuming. A schedule an assistant's change paused for
// review (PausedForReview) may be resumed by a person directly: the
// resume clears the reason and closes the review as decided by them, in
// one transaction. Never call it inside a transaction: Store.InTx opens
// its own (db.WithWriteTx does not join an outer one), which would split
// the work and could wait on the outer transaction's row lock.
func (s *Service) Resume(ctx context.Context, orgID, id, by uuid.UUID) (Schedule, error) {
	cur, err := s.store.Get(ctx, orgID, id)
	if err != nil {
		return Schedule{}, err
	}
	if !cur.Paused {
		return cur, nil
	}
	tt, err := compileTimetable(ModeCron, cur.Cron, nil, cur.Timezone, s.now())
	if err != nil {
		return Schedule{}, err
	}
	next := tt.expr.Next(s.now(), tt.loc)
	// With a review hook, every resume of a paused schedule closes its
	// review, whatever this read said (re-review N1): an assistant's mark
	// may land between this read and the write; closing none is a no-op.
	if s.reviews == nil {
		return s.store.SetPaused(ctx, orgID, id, false, &next)
	}
	var out Schedule
	err = s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		var err error
		if out, err = s.store.SetPaused(ctx, orgID, id, false, &next); err != nil {
			return err
		}
		if err := s.reviews.ScheduleResumed(ctx, orgID, id, by); err != nil {
			return fmt.Errorf("close the schedule's review: %w", err)
		}
		return nil
	})
	return out, err
}

// PauseForReview pauses a schedule because an assistant changed what it
// runs (spec 2026-11-25 C2): the reason PausedForReview tells its page to
// point at the review. A schedule a person paused gets the reason as well,
// so the notice shows before anyone resumes it. ok is false, and the
// schedule comes back as it is, when it was paused for review already.
func (s *Service) PauseForReview(ctx context.Context, orgID, id uuid.UUID) (Schedule, bool, error) {
	return s.store.PauseForReview(ctx, orgID, id)
}

// AcceptReviewAt is an approved review of a schedule a person had paused
// before the assistant's change: the reason goes, the schedule stays paused
// as that person left it, at the revision the approver saw.
func (s *Service) AcceptReviewAt(ctx context.Context, orgID, id uuid.UUID, revision int64) (Schedule, error) {
	return s.store.ClearReasonAt(ctx, orgID, id, revision)
}

// ListOfTemplates lists the schedules that run any of templateIDs.
func (s *Service) ListOfTemplates(ctx context.Context, orgID uuid.UUID, templateIDs []uuid.UUID) ([]Schedule, error) {
	return s.store.ListOfTemplates(ctx, orgID, templateIDs)
}

// ResumeAt is Resume at the revision a person saw (an approved resume
// request): a schedule changed since is ErrRevisionMismatch, never
// resumed unseen.
func (s *Service) ResumeAt(ctx context.Context, orgID, id uuid.UUID, revision int64) (Schedule, error) {
	cur, err := s.store.Get(ctx, orgID, id)
	if err != nil {
		return Schedule{}, err
	}
	if cur.Revision != revision {
		return Schedule{}, ErrRevisionMismatch
	}
	if !cur.Paused {
		return cur, nil
	}
	tt, err := compileTimetable(ModeCron, cur.Cron, nil, cur.Timezone, s.now())
	if err != nil {
		return Schedule{}, err
	}
	next := tt.expr.Next(s.now(), tt.loc)
	return s.store.SetPausedAt(ctx, orgID, id, false, &next, revision)
}

// PauseAll pauses every active schedule of the org and returns how many.
func (s *Service) PauseAll(ctx context.Context, orgID uuid.UUID) (int, error) {
	return s.store.PauseAll(ctx, orgID)
}

// RunNow fires the schedule once, outside its timetable, as the operator.
// It carries no idempotency key (enqueue's own doc comment): unlike the
// ticker's decision of a recurring due instant, each RunNow call is its own
// one-off occurrence, with no due instant to dedupe a retry against.
func (s *Service) RunNow(ctx context.Context, orgID, id, actor uuid.UUID) ([]jobs.Job, error) {
	sch, err := s.store.Get(ctx, orgID, id)
	if err != nil {
		return nil, err
	}
	now := s.now()
	run := Run{ID: s.newID(), OrgID: orgID, ScheduleID: id, DueAt: now, DecidedAt: now}
	created, err := s.enqueue(ctx, sch, &actor, nil, nil)
	if err != nil {
		run.Outcome, run.Reason = OutcomeFailed, failureReason(err)
	} else {
		run.Outcome, run.Reason, run.JobGroupID = OutcomeTriggered, "run now", &created[0].RunGroupID
	}
	if rerr := s.store.RecordRun(ctx, run); rerr != nil {
		// The run itself already happened (or definitively failed to
		// enqueue) — only its bookkeeping row is missing. Reporting this as
		// an operator-facing error (backlog 2.61) would invite a retry that
		// enqueues the template a second time: RunNow carries no
		// idempotency key, so unlike the ticker's retried decision, a
		// second RunNow call is a genuine second run, not a safe no-op.
		s.log.ErrorContext(ctx, "record run-now decision; the run itself still stands", "schedule", id, "org", orgID, "err", rerr)
	} else if terr := s.store.TrimRuns(ctx, orgID, id, keepRuns); terr != nil {
		// Same retention the ticker's own write-back applies to every
		// decided run (backlog 2.61: RunNow used to skip it, so a schedule
		// run "run now" over and over never trimmed). A failure here never
		// affects the operator-facing result: the run already recorded.
		s.log.ErrorContext(ctx, "trim schedule runs after run now", "schedule", id, "org", orgID, "err", terr)
	}
	return created, err
}

// DryRunNow starts the schedule's template once in Ansible's check mode,
// as the person actor (backlog 2.150), with the schedule's limit and extra
// vars and their untrusted marks; diff asks for --diff. A dry run is an
// ordinary manual run (only manual runs are dry runs, spec 2026-11-22 §1):
// it is not one of the schedule's runs, so nothing is recorded and the
// schedule's history, overlap guard and notifications see real runs only.
func (s *Service) DryRunNow(ctx context.Context, orgID, id, actor uuid.UUID, diff bool) ([]jobs.Job, error) {
	sch, err := s.store.Get(ctx, orgID, id)
	if err != nil {
		return nil, err
	}
	ctx = db.WithOrgScope(ctx, sch.OrgID)
	ov, err := s.revealOverrides(ctx, sch)
	if err != nil {
		return nil, err
	}
	if ov == nil {
		ov = &jobs.RunOverrides{}
	}
	ov.Check, ov.Diff = true, diff
	return s.runs.EnqueueRunWith(ctx, sch.OrgID, sch.TemplateID, jobs.RunRequest{Trigger: jobs.TriggerManual, Actor: &actor, Overrides: ov})
}

// Runs lists the newest recorded runs of one schedule. limit is clamped
// here, not only by the API (backlog 2.61): Runs is itself an exported
// entry point, and a non-positive or huge limit reaching Postgres directly
// is a database error, not a validation one — the same reasoning
// schedule_handlers.go's own clampListLimit comment already states for why
// that clamp alone isn't enough.
func (s *Service) Runs(ctx context.Context, orgID, id uuid.UUID, limit int) ([]Run, error) {
	if _, err := s.store.Get(ctx, orgID, id); err != nil {
		return nil, err
	}
	return s.store.Runs(ctx, orgID, id, clampRunsLimit(limit))
}

// runsLimitDefault and runsLimitMax mirror the API's own listLimitDefault/
// listLimitMax (schedule_handlers.go) for Runs' own defense-in-depth clamp.
const (
	runsLimitDefault = 50
	runsLimitMax     = 100
)

func clampRunsLimit(limit int) int {
	switch {
	case limit <= 0:
		return runsLimitDefault
	case limit > runsLimitMax:
		return runsLimitMax
	default:
		return limit
	}
}

// RunsBetween lists the organization's decisions due in [from, to), for
// the calendar.
func (s *Service) RunsBetween(ctx context.Context, orgID uuid.UUID, from, to time.Time) ([]Run, error) {
	return s.store.RunsBetween(ctx, orgID, from, to)
}

// Preview compiles an editor's input and lists the next five occurrences.
func (s *Service) Preview(in PreviewInput) (Preview, error) {
	now := s.now()
	tt, err := compileTimetable(in.Mode, in.Cron, in.Simple, in.Timezone, now)
	if err != nil {
		return Preview{}, err
	}
	return Preview{Cron: tt.cron, Description: describe(tt), Next: tt.expr.NextN(now, tt.loc, 5)}, nil
}

func describe(tt timetable) string {
	if tt.simple != nil {
		return tt.simple.Describe()
	}
	return cronexpr.Describe(tt.cron)
}

// enqueue reveals the schedule's overrides and enqueues one run with
// trigger schedule / trigger_ref schedule id, leaving out the exclude
// hosts, inside the schedule's org scope (the ticker's context carries
// none). occurrence is the due instant this enqueue fires for; nil for
// RunNow, which has no recurring occurrence to dedupe against (see
// occurrenceKey).
func (s *Service) enqueue(ctx context.Context, sch Schedule, actor *uuid.UUID, exclude []uuid.UUID, occurrence *time.Time) ([]jobs.Job, error) {
	ctx = db.WithOrgScope(ctx, sch.OrgID)
	ov, err := s.revealOverrides(ctx, sch)
	if err != nil {
		return nil, err
	}
	ref := sch.ID
	var key string
	if occurrence != nil {
		key = occurrenceKey(sch.ID, *occurrence)
	}
	return s.runs.EnqueueRunWith(ctx, sch.OrgID, sch.TemplateID, jobs.RunRequest{
		Trigger: jobs.TriggerSchedule, TriggerRef: &ref, Actor: actor, Overrides: ov, ExcludeHosts: exclude,
		IdempotencyKey: key,
	})
}

// revealOverrides is the schedule's sealed limit and extra vars as a
// run's overrides, with their untrusted marks; nil when it has none. A
// real run asks to keep them for a retry of its failed hosts (backlog
// 2.55); the queue keeps nothing that sets a secret-typed field.
func (s *Service) revealOverrides(ctx context.Context, sch Schedule) (*jobs.RunOverrides, error) {
	if sch.Overrides.Empty() {
		return nil, nil
	}
	revealed, err := s.tmpl.RevealOverrides(ctx, sch.OrgID, sch.TemplateID, sch.Overrides, AAD(sch.OrgID, sch.ID))
	if err != nil {
		return nil, fmt.Errorf("reveal overrides: %w", err)
	}
	out := &jobs.RunOverrides{Limit: revealed.Limit, ExtraVars: revealed.ExtraVars,
		UntrustedLimit: sch.UntrustedLimit, UntrustedVars: sch.UntrustedExtraVars, KeepForRetry: true}
	if out.UntrustedLimit || out.UntrustedVars {
		// An approved schedule request set them (spec 2026-11-25 C); the
		// claim judges them as such whatever the job's trigger (a dry run
		// is a manual run, backlog 2.150).
		out.UntrustedSource = jobs.UntrustedFromScheduleRequest
	}
	return out, nil
}

// occurrenceKey names one due occurrence of a schedule — the schedule and
// the instant it fired for — as the jobs.RunRequest.IdempotencyKey a
// retried Decide of the SAME occurrence reproduces exactly (backlog 2.60):
// due_sql.go's processRow writes the run and advances next_run_at under a
// savepoint AFTER decide has already enqueued; if that write-back fails,
// sch.NextRunAt — and so the due instant the next tick decides again — is
// unchanged, so the retried enqueue's key collides with the first attempt's
// and EnqueueRunWith replays it instead of creating a second run. RunNow
// never calls this: each click is deliberately its own occurrence, with no
// due instant to key on (see enqueue's own doc comment).
func occurrenceKey(scheduleID uuid.UUID, occurrence time.Time) string {
	return "schedule:" + scheduleID.String() + ":" + occurrence.UTC().Format(time.RFC3339Nano)
}

// failureReason is the generic, value-free reason a failed run records;
// the detail goes to the manager log.
func failureReason(err error) string {
	var ve *schema.ValidationError
	switch {
	case errors.Is(err, jobs.ErrEmptyScope):
		return "the template's scope resolves to no host"
	case errors.Is(err, jobs.ErrHostKeyChanged):
		return "every targeted host has a changed host key"
	case errors.Is(err, jobs.ErrNotFound), errors.Is(err, templates.ErrNotFound):
		return "the job template no longer exists"
	// A projection of an installation-owned definition (spec v0.2f) whose
	// playbook has not been registered in this organization yet
	// (jobs.ErrTemplateNotReady's own doc comment) — distinct from the
	// "no longer exists" case above: the template IS there, the tick just
	// cannot run it yet, which is worth recording precisely rather than
	// falling through to the value-free default below.
	case errors.Is(err, jobs.ErrTemplateNotReady):
		return "the template's playbook has not been registered in this organization yet"
	case errors.As(err, &ve), errors.Is(err, templates.ErrInvalidInput):
		return "the schedule's overrides no longer match the template"
	}
	return "could not enqueue the run (see the manager log)"
}
