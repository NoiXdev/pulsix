package maintenance

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
)

// SQLStore is the org-scoped window store.
type SQLStore struct {
	d *db.DB
	q *gen.Queries
}

// NewSQLStore builds the store on *db.DB so every statement runs in the
// request's org scope.
func NewSQLStore(d *db.DB) *SQLStore { return &SQLStore{d: d, q: gen.New(d)} }

// errStale is Update's "no row at this revision" inside its transaction.
var errStale = errors.New("no window at this revision")

// columns maps a window onto its nullable columns.
type columns struct {
	hostID, groupID, monitoringGroupID, clusterID pgtype.UUID
	startsAt, endsAt                              pgtype.Timestamptz
	cron, timezone                                *string
	duration                                      *int32
}

func toColumns(w Window) columns {
	var c columns
	switch w.TargetKind {
	case TargetHost:
		c.hostID = db.NullUUID(w.TargetID)
	case TargetGroup:
		c.groupID = db.NullUUID(w.TargetID)
	case TargetMonitoringGroup:
		c.monitoringGroupID = db.NullUUID(w.TargetID)
	case TargetCluster:
		c.clusterID = db.NullUUID(w.TargetID)
	}
	if w.Recurring() {
		cron, tz := w.Cron, w.Timezone
		secs := int32(w.Duration / time.Second) //nolint:gosec // ≤ 31 days, validated
		c.cron, c.timezone, c.duration = &cron, &tz, &secs
	} else {
		c.startsAt, c.endsAt = db.NullTime(w.StartsAt), db.NullTime(w.EndsAt)
	}
	return c
}

// Create writes the window and its pages in one transaction (plan 5A-3 R6).
func (st *SQLStore) Create(ctx context.Context, w Window) (Window, error) {
	c := toColumns(w)
	err := st.d.WithWriteTx(ctx, w.OrgID, func(ctx context.Context) error {
		if _, err := st.q.CreateMaintenanceWindow(ctx, gen.CreateMaintenanceWindowParams{
			ID: w.ID, OrgID: w.OrgID, Name: w.Name, TargetKind: string(w.TargetKind), HostID: c.hostID, GroupID: c.groupID,
			MonitoringGroupID: c.monitoringGroupID, ClusterID: c.clusterID, StartsAt: c.startsAt, EndsAt: c.endsAt, Cron: c.cron,
			DurationSeconds: c.duration, Timezone: c.timezone, Note: w.Note, Reason: string(reasonOrDefault(w.Reason)),
			CreatedBy: db.NullUUID(w.CreatedBy), Visibility: string(visibilityOrDefault(w.Visibility)), PublicTitle: w.PublicTitle, PublicText: w.PublicText,
		}); err != nil {
			return err
		}
		return st.insertPages(ctx, w)
	})
	if err := mapWriteErr(err); err != nil {
		return Window{}, fmt.Errorf("create maintenance window: %w", err)
	}
	return st.Get(ctx, w.OrgID, w.ID)
}

// insertPages links w to its pages.
func (st *SQLStore) insertPages(ctx context.Context, w Window) error {
	if len(w.Pages) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(w.Pages))
	for i, p := range w.Pages {
		ids[i] = p.ID
	}
	return st.q.InsertMaintenanceWindowPages(ctx, gen.InsertMaintenanceWindowPagesParams{OrgID: w.OrgID, WindowID: w.ID, PageIds: ids})
}

// pagesOf reads the organization's window links (one window's when id is
// set), by window, ordered by page name.
func (st *SQLStore) pagesOf(ctx context.Context, orgID uuid.UUID, id *uuid.UUID) (map[uuid.UUID][]PageRef, error) {
	rows, err := st.q.ListMaintenanceWindowPages(ctx, gen.ListMaintenanceWindowPagesParams{OrgID: orgID, WindowID: db.NullUUID(id)})
	if err != nil {
		return nil, fmt.Errorf("list maintenance window pages: %w", err)
	}
	out := map[uuid.UUID][]PageRef{}
	for _, r := range rows {
		out[r.WindowID] = append(out[r.WindowID], PageRef{ID: r.PageID, Name: r.PageName})
	}
	return out, nil
}

// PublicWindowsForPage implements Store: the public maintenance windows
// linked to the page, with only their public words and timetable, without
// one-off windows that ended by now.
func (st *SQLStore) PublicWindowsForPage(ctx context.Context, orgID, pageID uuid.UUID, now time.Time) ([]Window, error) {
	rows, err := st.q.ListPublicMaintenanceWindowsForPage(ctx, gen.ListPublicMaintenanceWindowsForPageParams{OrgID: orgID, PageID: pageID, Now: now})
	if err != nil {
		return nil, fmt.Errorf("list public maintenance windows of a page: %w", err)
	}
	out := make([]Window, len(rows))
	for i, r := range rows {
		w := Window{
			ID: r.ID, OrgID: orgID, Reason: ReasonMaintenance, Visibility: VisibilityPublic, PublicTitle: r.PublicTitle, PublicText: r.PublicText,
			StartsAt: db.TimePtr(r.StartsAt), EndsAt: db.TimePtr(r.EndsAt), LinkedAt: r.LinkedAt,
		}
		setTimetable(&w, r.Cron, r.Timezone, r.DurationSeconds)
		out[i] = w
	}
	return out, nil
}

func (st *SQLStore) Get(ctx context.Context, orgID, id uuid.UUID) (Window, error) {
	row, err := st.q.GetMaintenanceWindow(ctx, gen.GetMaintenanceWindowParams{OrgID: orgID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return Window{}, ErrNotFound
	}
	if err != nil {
		return Window{}, fmt.Errorf("get maintenance window: %w", err)
	}
	pages, err := st.pagesOf(ctx, orgID, &id)
	if err != nil {
		return Window{}, err
	}
	w := toWindow(gen.ListMaintenanceWindowsRow(row))
	w.Pages = pages[id]
	return w, nil
}

func (st *SQLStore) List(ctx context.Context, orgID uuid.UUID) ([]Window, error) {
	rows, err := st.q.ListMaintenanceWindows(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("list maintenance windows: %w", err)
	}
	pages, err := st.pagesOf(ctx, orgID, nil)
	if err != nil {
		return nil, err
	}
	out := make([]Window, len(rows))
	for i, r := range rows {
		out[i] = toWindow(r)
		out[i].Pages = pages[r.ID]
	}
	return out, nil
}

// Update replaces the window and its pages in one transaction when
// revision is still current (plan 5A-3 R6).
func (st *SQLStore) Update(ctx context.Context, w Window, revision int64) (Window, error) {
	c := toColumns(w)
	err := st.d.WithWriteTx(ctx, w.OrgID, func(ctx context.Context) error {
		n, err := st.q.UpdateMaintenanceWindow(ctx, gen.UpdateMaintenanceWindowParams{
			Name: w.Name, TargetKind: string(w.TargetKind), HostID: c.hostID, GroupID: c.groupID,
			MonitoringGroupID: c.monitoringGroupID, ClusterID: c.clusterID, StartsAt: c.startsAt, EndsAt: c.endsAt, Cron: c.cron,
			DurationSeconds: c.duration, Timezone: c.timezone, Note: w.Note, Reason: string(reasonOrDefault(w.Reason)),
			Visibility: string(visibilityOrDefault(w.Visibility)), PublicTitle: w.PublicTitle, PublicText: w.PublicText,
			OrgID: w.OrgID, ID: w.ID, Revision: revision,
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return errStale
		}
		if w.KeepPages {
			return nil
		}
		keep := make([]uuid.UUID, len(w.Pages))
		for i, p := range w.Pages {
			keep[i] = p.ID
		}
		// A page the window keeps keeps its link time (status page
		// subscriptions, fix round 1, M2).
		if err := st.q.DeleteMaintenanceWindowPages(ctx, gen.DeleteMaintenanceWindowPagesParams{OrgID: w.OrgID, WindowID: w.ID, KeepIds: keep}); err != nil {
			return err
		}
		return st.insertPages(ctx, w)
	})
	if errors.Is(err, errStale) {
		if _, gerr := st.Get(ctx, w.OrgID, w.ID); gerr != nil {
			return Window{}, gerr
		}
		return Window{}, ErrRevisionMismatch
	}
	if err := mapWriteErr(err); err != nil {
		return Window{}, fmt.Errorf("update maintenance window: %w", err)
	}
	return st.Get(ctx, w.OrgID, w.ID)
}

func (st *SQLStore) Delete(ctx context.Context, orgID, id uuid.UUID) error {
	n, err := st.q.DeleteMaintenanceWindow(ctx, gen.DeleteMaintenanceWindowParams{OrgID: orgID, ID: id})
	if err != nil {
		return fmt.Errorf("delete maintenance window: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// mapWriteErr turns constraint violations into sentinels: a taken name,
// and a target that is not a host or group of the organization.
func mapWriteErr(err error) error {
	switch {
	case err == nil:
		return nil
	case db.IsUniqueViolation(err):
		return ErrNameTaken
	case db.IsForeignKeyViolation(err) && db.ConstraintName(err) == "maintenance_window_pages_page_fkey":
		return fmt.Errorf("%w: a status page does not exist", ErrInvalidInput)
	case db.IsForeignKeyViolation(err):
		return fmt.Errorf("%w: the target does not exist", ErrInvalidInput)
	}
	return err
}

// reasonOrDefault is where "an unset reason means maintenance" is
// decided, for the whole package. The store applies it to a Window built
// directly rather than through Service.Create/Update — otherwise an empty
// Reason would reach the NOT NULL, CHECK-constrained column as "" and be
// rejected instead of defaulting — and normalize (validate.go) and
// HostsInMaintenance (service.go) read through it rather than restating
// it (backlog 4.21).
func reasonOrDefault(r Reason) Reason {
	if r == "" {
		return ReasonMaintenance
	}
	return r
}

// visibilityOrDefault is reasonOrDefault's twin for a Window built
// directly: no visibility is internal.
func visibilityOrDefault(v Visibility) Visibility {
	if v == "" {
		return VisibilityInternal
	}
	return v
}

func toWindow(r gen.ListMaintenanceWindowsRow) Window {
	w := Window{
		ID: r.ID, OrgID: r.OrgID, Name: r.Name, TargetKind: TargetKind(r.TargetKind), TargetName: r.TargetName,
		StartsAt: db.TimePtr(r.StartsAt), EndsAt: db.TimePtr(r.EndsAt), Note: r.Note, Reason: Reason(r.Reason),
		CreatedBy: db.UUIDPtr(r.CreatedBy), CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Revision: r.Revision,
		Visibility: Visibility(r.Visibility), PublicTitle: r.PublicTitle, PublicText: r.PublicText,
	}
	switch w.TargetKind {
	case TargetHost:
		w.TargetID = db.UUIDPtr(r.HostID)
	case TargetGroup:
		w.TargetID = db.UUIDPtr(r.GroupID)
	case TargetMonitoringGroup:
		w.TargetID = db.UUIDPtr(r.MonitoringGroupID)
	case TargetCluster:
		w.TargetID = db.UUIDPtr(r.ClusterID)
	}
	setTimetable(&w, r.Cron, r.Timezone, r.DurationSeconds)
	return w
}

// setTimetable fills a recurring window's nullable columns.
func setTimetable(w *Window, cron, timezone *string, seconds *int32) {
	if cron != nil {
		w.Cron = *cron
	}
	if timezone != nil {
		w.Timezone = *timezone
	}
	if seconds != nil {
		w.Duration = time.Duration(*seconds) * time.Second
	}
}
