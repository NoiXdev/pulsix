package incidents

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
)

// SQLStore implements Store with sqlc queries on the shared *db.DB, so
// every statement joins a transaction bound to its context.
type SQLStore struct {
	d *db.DB
	q *gen.Queries
}

// NewSQLStore builds the store on d.
func NewSQLStore(d *db.DB) *SQLStore { return &SQLStore{d: d, q: gen.New(d)} }

// InTx implements Store.
func (s *SQLStore) InTx(ctx context.Context, orgID uuid.UUID, fn func(ctx context.Context) error) error {
	return s.d.WithWriteTx(ctx, orgID, fn)
}

// Lock implements Store.
func (s *SQLStore) Lock(ctx context.Context, orgID, id uuid.UUID) error {
	_, err := s.q.LockIncident(ctx, gen.LockIncidentParams{OrgID: orgID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("lock incident: %w", err)
	}
	return nil
}

// Create implements Store.
func (s *SQLStore) Create(ctx context.Context, inc Incident) error {
	err := s.q.CreateIncident(ctx, gen.CreateIncidentParams{
		ID: inc.ID, OrgID: inc.OrgID, Title: inc.Title, Status: string(inc.Status), Impact: string(inc.Impact),
		AlertID: db.NullUUID(inc.AlertID), CreatedBy: db.NullUUID(inc.CreatedBy), CreatedAt: inc.CreatedAt,
	})
	if err := mapWriteErr(err); err != nil {
		return fmt.Errorf("create incident: %w", err)
	}
	return nil
}

// Get implements Store.
func (s *SQLStore) Get(ctx context.Context, orgID, id uuid.UUID) (Incident, error) {
	r, err := s.q.GetIncident(ctx, gen.GetIncidentParams{OrgID: orgID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return Incident{}, ErrNotFound
	}
	if err != nil {
		return Incident{}, fmt.Errorf("get incident: %w", err)
	}
	list := []Incident{incidentFrom(r)}
	if err := s.links(ctx, orgID, list); err != nil {
		return Incident{}, err
	}
	ups, err := s.Updates(ctx, orgID, []uuid.UUID{id})
	if err != nil {
		return Incident{}, err
	}
	list[0].Updates = ups[id]
	return list[0], nil
}

// List implements Store.
func (s *SQLStore) List(ctx context.Context, orgID uuid.UUID, f Filter, limit int) ([]Incident, error) {
	p := gen.ListIncidentsParams{OrgID: orgID, PageID: db.NullUUID(f.PageID), MaxRows: int32(limit)} //nolint:gosec // limit is MaxListed
	if f.Status != "" {
		p.Status = &f.Status
	}
	rows, err := s.q.ListIncidents(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("list incidents: %w", err)
	}
	out := make([]Incident, len(rows))
	for i, r := range rows {
		out[i] = incidentFrom(r)
	}
	return out, s.links(ctx, orgID, out)
}

// links fills the incidents' pages and components.
func (s *SQLStore) links(ctx context.Context, orgID uuid.UUID, list []Incident) error {
	if len(list) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(list))
	at := make(map[uuid.UUID]int, len(list))
	for i, inc := range list {
		ids[i], at[inc.ID] = inc.ID, i
	}
	pages, err := s.q.ListIncidentPages(ctx, gen.ListIncidentPagesParams{OrgID: orgID, IncidentIds: ids})
	if err != nil {
		return fmt.Errorf("list incident pages: %w", err)
	}
	for _, p := range pages {
		inc := &list[at[p.IncidentID]]
		inc.Pages = append(inc.Pages, PageRef{ID: p.PageID, Name: p.PageName})
	}
	comps, err := s.q.ListIncidentComponents(ctx, gen.ListIncidentComponentsParams{OrgID: orgID, IncidentIds: ids})
	if err != nil {
		return fmt.Errorf("list incident components: %w", err)
	}
	for _, c := range comps {
		inc := &list[at[c.IncidentID]]
		inc.Components = append(inc.Components, ComponentRef{ID: c.ComponentID, PageID: c.PageID, Name: c.DisplayName})
	}
	return nil
}

// SetSettings implements Store.
func (s *SQLStore) SetSettings(ctx context.Context, orgID, id uuid.UUID, title string, impact Impact, at time.Time) error {
	n, err := s.q.UpdateIncident(ctx, gen.UpdateIncidentParams{OrgID: orgID, ID: id, Title: title, Impact: string(impact), UpdatedAt: at})
	return affected("update incident", n, err)
}

// SetStatus implements Store.
func (s *SQLStore) SetStatus(ctx context.Context, orgID, id uuid.UUID, status Status, resolvedAt *time.Time, at time.Time) error {
	err := s.q.SetIncidentStatus(ctx, gen.SetIncidentStatusParams{OrgID: orgID, ID: id, Status: string(status), ResolvedAt: db.NullTime(resolvedAt), UpdatedAt: at})
	if err != nil {
		return fmt.Errorf("set incident status: %w", err)
	}
	return nil
}

// Delete implements Store.
func (s *SQLStore) Delete(ctx context.Context, orgID, id uuid.UUID) error {
	n, err := s.q.DeleteIncident(ctx, gen.DeleteIncidentParams{OrgID: orgID, ID: id})
	return affected("delete incident", n, err)
}

// SetLinks implements Store.
func (s *SQLStore) SetLinks(ctx context.Context, orgID, id uuid.UUID, pages, components []uuid.UUID, at time.Time) error {
	if err := s.q.DeleteIncidentPages(ctx, gen.DeleteIncidentPagesParams{OrgID: orgID, IncidentID: id, KeepIds: pages}); err != nil {
		return fmt.Errorf("delete incident pages: %w", err)
	}
	if err := s.q.DeleteIncidentComponents(ctx, gen.DeleteIncidentComponentsParams{OrgID: orgID, IncidentID: id}); err != nil {
		return fmt.Errorf("delete incident components: %w", err)
	}
	if len(pages) > 0 {
		if err := mapWriteErr(s.q.InsertIncidentPages(ctx, gen.InsertIncidentPagesParams{OrgID: orgID, IncidentID: id, PageIds: pages, LinkedAt: at})); err != nil {
			return fmt.Errorf("link incident pages: %w", err)
		}
	}
	if len(components) > 0 {
		if err := mapWriteErr(s.q.InsertIncidentComponents(ctx, gen.InsertIncidentComponentsParams{OrgID: orgID, IncidentID: id, ComponentIds: components})); err != nil {
			return fmt.Errorf("link incident components: %w", err)
		}
	}
	return nil
}

// ComponentPages implements Store.
func (s *SQLStore) ComponentPages(ctx context.Context, orgID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]uuid.UUID, error) {
	rows, err := s.q.ListComponentPages(ctx, gen.ListComponentPagesParams{OrgID: orgID, Ids: ids})
	if err != nil {
		return nil, fmt.Errorf("list component pages: %w", err)
	}
	out := make(map[uuid.UUID]uuid.UUID, len(rows))
	for _, r := range rows {
		out[r.ID] = r.PageID
	}
	return out, nil
}

// InsertUpdate implements Store.
func (s *SQLStore) InsertUpdate(ctx context.Context, orgID uuid.UUID, u Update) error {
	err := s.q.InsertIncidentUpdate(ctx, gen.InsertIncidentUpdateParams{
		ID: u.ID, OrgID: orgID, IncidentID: u.IncidentID, Status: string(u.Status), Body: u.Body, CreatedAt: u.CreatedAt, CreatedBy: db.NullUUID(u.CreatedBy),
	})
	if db.IsForeignKeyViolation(err) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("insert incident update: %w", err)
	}
	return nil
}

// Updates implements Store.
func (s *SQLStore) Updates(ctx context.Context, orgID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID][]Update, error) {
	out := make(map[uuid.UUID][]Update, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.q.ListIncidentUpdates(ctx, gen.ListIncidentUpdatesParams{OrgID: orgID, IncidentIds: ids})
	if err != nil {
		return nil, fmt.Errorf("list incident updates: %w", err)
	}
	for _, r := range rows {
		out[r.IncidentID] = append(out[r.IncidentID], Update{
			ID: r.ID, IncidentID: r.IncidentID, Status: Status(r.Status), Body: r.Body, CreatedAt: r.CreatedAt,
			CreatedBy: db.UUIDPtr(r.CreatedBy), EditedAt: db.TimePtr(r.EditedAt), EditedBy: db.UUIDPtr(r.EditedBy),
		})
	}
	return out, nil
}

// EditUpdate implements Store.
func (s *SQLStore) EditUpdate(ctx context.Context, orgID uuid.UUID, u Update) error {
	n, err := s.q.EditIncidentUpdate(ctx, gen.EditIncidentUpdateParams{
		OrgID: orgID, IncidentID: u.IncidentID, ID: u.ID, Body: u.Body, EditedAt: db.NullTime(u.EditedAt), EditedBy: db.NullUUID(u.EditedBy),
	})
	return affected("edit incident update", n, err)
}

// DeleteUpdate implements Store.
func (s *SQLStore) DeleteUpdate(ctx context.Context, orgID, incidentID, id uuid.UUID) error {
	n, err := s.q.DeleteIncidentUpdate(ctx, gen.DeleteIncidentUpdateParams{OrgID: orgID, IncidentID: incidentID, ID: id})
	return affected("delete incident update", n, err)
}

// ComponentsForTargets implements Store.
func (s *SQLStore) ComponentsForTargets(ctx context.Context, orgID uuid.UUID, hosts, groups []uuid.UUID) ([]ComponentRef, error) {
	if hosts == nil {
		hosts = []uuid.UUID{}
	}
	if groups == nil {
		groups = []uuid.UUID{}
	}
	rows, err := s.q.ListComponentsForTargets(ctx, gen.ListComponentsForTargetsParams{OrgID: orgID, HostIds: hosts, GroupIds: groups})
	if err != nil {
		return nil, fmt.Errorf("list components for targets: %w", err)
	}
	out := make([]ComponentRef, len(rows))
	for i, r := range rows {
		out[i] = ComponentRef{ID: r.ID, PageID: r.PageID}
	}
	return out, nil
}

// AlertHost implements Store.
func (s *SQLStore) AlertHost(ctx context.Context, orgID, alertID uuid.UUID) (*uuid.UUID, error) {
	h, err := s.q.GetAlertHost(ctx, gen.GetAlertHostParams{OrgID: orgID, ID: alertID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read alert host: %w", err)
	}
	return db.UUIDPtr(h), nil
}

// PageIncidents implements Store in five bounded statements: the open
// impacts and markers, the shown incidents, the tooltips' timeline, the
// page components of both, and the newest q.MaxUpdates updates of each
// shown incident (ruling R29).
func (s *SQLStore) PageIncidents(ctx context.Context, orgID, pageID uuid.UUID, q PageQuery) (PageRead, error) {
	var out PageRead
	impacts, err := s.q.ListPageOpenImpacts(ctx, gen.ListPageOpenImpactsParams{OrgID: orgID, PageID: pageID})
	if err != nil {
		return PageRead{}, fmt.Errorf("list open incident impacts: %w", err)
	}
	for _, r := range impacts {
		if imp := Impact(r.Impact); !slices.Contains(out.OpenImpacts, imp) {
			out.OpenImpacts = append(out.OpenImpacts, imp)
		}
		if c := db.UUIDPtr(r.ComponentID); c != nil && !slices.Contains(out.Affected, *c) {
			out.Affected = append(out.Affected, *c)
		}
	}
	shown, err := s.q.ListPageShownIncidents(ctx, gen.ListPageShownIncidentsParams{
		OrgID: orgID, PageID: pageID, PastSince: pgtype.Timestamptz{Time: q.PastSince, Valid: true},
		MaxOpen: int32(q.MaxOpen), MaxPast: int32(q.MaxPast), //nolint:gosec // small constants
	})
	if err != nil {
		return PageRead{}, fmt.Errorf("list shown incidents: %w", err)
	}
	ids := make([]uuid.UUID, len(shown))
	for i, r := range shown {
		out.Shown = append(out.Shown, Incident{ID: r.ID, OrgID: orgID, Title: r.Title, Status: Status(r.Status), Impact: Impact(r.Impact), CreatedAt: r.CreatedAt, ResolvedAt: db.TimePtr(r.ResolvedAt)})
		ids[i] = r.ID
	}
	timeline, err := s.q.ListPageTimeline(ctx, gen.ListPageTimelineParams{
		OrgID: orgID, PageID: pageID, Since: pgtype.Timestamptz{Time: q.TimelineSince, Valid: true}, MaxIncidents: int32(q.MaxTimeline), //nolint:gosec // a small constant
	})
	if err != nil {
		return PageRead{}, fmt.Errorf("list incident timeline: %w", err)
	}
	at := map[uuid.UUID]int{}
	for _, r := range timeline {
		i, ok := at[r.ID]
		if !ok {
			i = len(out.Timeline)
			at[r.ID] = i
			out.Timeline = append(out.Timeline, Incident{ID: r.ID, OrgID: orgID, Title: r.Title})
			ids = append(ids, r.ID)
		}
		out.Timeline[i].Updates = append(out.Timeline[i].Updates, Update{IncidentID: r.ID, Status: Status(r.Status), CreatedAt: r.CreatedAt})
	}
	if len(ids) == 0 {
		return out, nil
	}
	comps, err := s.q.ListIncidentPageComponents(ctx, gen.ListIncidentPageComponentsParams{OrgID: orgID, PageID: pageID, IncidentIds: ids})
	if err != nil {
		return PageRead{}, fmt.Errorf("list incident page components: %w", err)
	}
	for _, c := range comps {
		ref := ComponentRef{ID: c.ComponentID, PageID: pageID}
		for i := range out.Shown {
			if out.Shown[i].ID == c.IncidentID {
				out.Shown[i].Components = append(out.Shown[i].Components, ref)
			}
		}
		if i, ok := at[c.IncidentID]; ok {
			out.Timeline[i].Components = append(out.Timeline[i].Components, ref)
		}
	}
	if len(out.Shown) == 0 {
		return out, nil
	}
	rows, err := s.q.ListNewestIncidentUpdates(ctx, gen.ListNewestIncidentUpdatesParams{
		OrgID: orgID, IncidentIds: ids[:len(out.Shown)], MaxPerIncident: int32(q.MaxUpdates), //nolint:gosec // a small constant
	})
	if err != nil {
		return PageRead{}, fmt.Errorf("list newest incident updates: %w", err)
	}
	for i := range out.Shown {
		for _, r := range rows {
			if r.IncidentID != out.Shown[i].ID {
				continue
			}
			out.Shown[i].Updates = append(out.Shown[i].Updates, Update{ID: r.ID, IncidentID: r.IncidentID, Status: Status(r.Status), Body: r.Body, CreatedAt: r.CreatedAt})
			out.Shown[i].EarlierUpdates = max(0, int(r.Total)-q.MaxUpdates)
		}
	}
	return out, nil
}

// mapWriteErr turns a link or alert that is not the organization's into
// ErrInvalidInput, by constraint name.
func mapWriteErr(err error) error {
	if err == nil || !db.IsForeignKeyViolation(err) {
		return err
	}
	switch db.ConstraintName(err) {
	case "incidents_alert_fkey":
		return invalid("the alert does not exist")
	case "incident_pages_page_fkey":
		return invalid("a status page does not exist")
	case "incident_components_component_fkey":
		return invalid("a component does not exist")
	case "incident_pages_incident_fkey", "incident_components_incident_fkey":
		return ErrNotFound
	}
	return err
}

func affected(what string, n int64, err error) error {
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func incidentFrom(r gen.Incident) Incident {
	return Incident{
		ID: r.ID, OrgID: r.OrgID, Title: r.Title, Status: Status(r.Status), Impact: Impact(r.Impact), AlertID: db.UUIDPtr(r.AlertID),
		CreatedBy: db.UUIDPtr(r.CreatedBy), CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, ResolvedAt: db.TimePtr(r.ResolvedAt),
	}
}
