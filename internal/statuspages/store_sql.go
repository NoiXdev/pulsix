package statuspages

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
)

// SQLStore implements Store and StateReader with sqlc queries on the
// shared *db.DB, so every statement joins a transaction bound to its
// context.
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

// LockPage implements Store.
func (s *SQLStore) LockPage(ctx context.Context, orgID, pageID uuid.UUID) error {
	_, err := s.q.LockStatusPage(ctx, gen.LockStatusPageParams{OrgID: orgID, ID: pageID})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("lock status page: %w", err)
	}
	return nil
}

// LockPages implements Store.
func (s *SQLStore) LockPages(ctx context.Context, orgID uuid.UUID) error {
	if err := s.q.LockStatusPagesOfOrg(ctx, orgID); err != nil {
		return fmt.Errorf("lock status pages of organization: %w", err)
	}
	return nil
}

// CountPages implements Store.
func (s *SQLStore) CountPages(ctx context.Context, orgID uuid.UUID) (int, error) {
	n, err := s.q.CountStatusPages(ctx, orgID)
	if err != nil {
		return 0, fmt.Errorf("count status pages: %w", err)
	}
	return int(n), nil
}

// CreatePage implements Store.
func (s *SQLStore) CreatePage(ctx context.Context, p Page) (Page, error) {
	r, err := s.q.CreateStatusPage(ctx, gen.CreateStatusPageParams{
		ID: p.ID, OrgID: p.OrgID, Slug: p.Slug, Name: p.Name, Description: p.Description, Language: p.Language, Timezone: p.Timezone,
	})
	if db.IsUniqueViolation(err) {
		return Page{}, ErrSlugTaken
	}
	if err != nil {
		return Page{}, fmt.Errorf("create status page: %w", err)
	}
	return pageFrom(r, 0, ""), nil
}

// ListPages implements Store.
func (s *SQLStore) ListPages(ctx context.Context, orgID uuid.UUID) ([]Page, error) {
	rows, err := s.q.ListStatusPages(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("list status pages: %w", err)
	}
	out := make([]Page, len(rows))
	for i, r := range rows {
		out[i] = pageFrom(r.StatusPage, r.ComponentCount, r.LogoHash)
	}
	return out, nil
}

// GetPage implements Store.
func (s *SQLStore) GetPage(ctx context.Context, orgID, id uuid.UUID) (Page, error) {
	r, err := s.q.GetStatusPage(ctx, gen.GetStatusPageParams{OrgID: orgID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return Page{}, ErrNotFound
	}
	if err != nil {
		return Page{}, fmt.Errorf("get status page: %w", err)
	}
	return pageFrom(r.StatusPage, r.ComponentCount, r.LogoHash), nil
}

// UpdatePage implements Store.
func (s *SQLStore) UpdatePage(ctx context.Context, p Page) (Page, error) {
	_, err := s.q.UpdateStatusPage(ctx, gen.UpdateStatusPageParams{
		OrgID: p.OrgID, ID: p.ID, Slug: p.Slug, Name: p.Name, Description: p.Description,
		Published: p.Published, Language: p.Language, Timezone: p.Timezone,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Page{}, ErrNotFound
	}
	if db.IsUniqueViolation(err) {
		return Page{}, ErrSlugTaken
	}
	if err != nil {
		return Page{}, fmt.Errorf("update status page: %w", err)
	}
	return s.GetPage(ctx, p.OrgID, p.ID)
}

// DeletePage implements Store.
func (s *SQLStore) DeletePage(ctx context.Context, orgID, id uuid.UUID) error {
	n, err := s.q.DeleteStatusPage(ctx, gen.DeleteStatusPageParams{OrgID: orgID, ID: id})
	return affected("delete status page", n, err)
}

// CountSections implements Store.
func (s *SQLStore) CountSections(ctx context.Context, orgID, pageID uuid.UUID) (int, error) {
	n, err := s.q.CountStatusSections(ctx, gen.CountStatusSectionsParams{OrgID: orgID, PageID: pageID})
	if err != nil {
		return 0, fmt.Errorf("count status page sections: %w", err)
	}
	return int(n), nil
}

// CreateSection implements Store.
func (s *SQLStore) CreateSection(ctx context.Context, orgID uuid.UUID, sec Section) (Section, error) {
	r, err := s.q.CreateStatusSection(ctx, gen.CreateStatusSectionParams{ID: sec.ID, OrgID: orgID, PageID: sec.PageID, Title: sec.Title})
	if db.IsForeignKeyViolation(err) {
		return Section{}, ErrNotFound
	}
	if err != nil {
		return Section{}, fmt.Errorf("create status page section: %w", err)
	}
	return sectionFrom(r), nil
}

// ListSections implements Store.
func (s *SQLStore) ListSections(ctx context.Context, orgID, pageID uuid.UUID) ([]Section, error) {
	rows, err := s.q.ListStatusSections(ctx, gen.ListStatusSectionsParams{OrgID: orgID, PageID: pageID})
	if err != nil {
		return nil, fmt.Errorf("list status page sections: %w", err)
	}
	out := make([]Section, len(rows))
	for i, r := range rows {
		out[i] = sectionFrom(r)
	}
	return out, nil
}

// UpdateSection implements Store.
func (s *SQLStore) UpdateSection(ctx context.Context, orgID uuid.UUID, sec Section) (Section, error) {
	r, err := s.q.UpdateStatusSection(ctx, gen.UpdateStatusSectionParams{OrgID: orgID, PageID: sec.PageID, ID: sec.ID, Title: sec.Title})
	if errors.Is(err, pgx.ErrNoRows) {
		return Section{}, ErrNotFound
	}
	if err != nil {
		return Section{}, fmt.Errorf("update status page section: %w", err)
	}
	return sectionFrom(r), nil
}

// DeleteSection implements Store.
func (s *SQLStore) DeleteSection(ctx context.Context, orgID, pageID, id uuid.UUID) error {
	n, err := s.q.DeleteStatusSection(ctx, gen.DeleteStatusSectionParams{OrgID: orgID, PageID: pageID, ID: id})
	return affected("delete status page section", n, err)
}

// SetSectionPosition implements Store.
func (s *SQLStore) SetSectionPosition(ctx context.Context, orgID, pageID, id uuid.UUID, pos int) error {
	if err := s.q.SetStatusSectionPosition(ctx, gen.SetStatusSectionPositionParams{
		OrgID: orgID, PageID: pageID, ID: id, Position: int32(pos), //nolint:gosec // bounded by MaxSectionsPerPage
	}); err != nil {
		return fmt.Errorf("position status page section: %w", err)
	}
	return nil
}

// CountComponents implements Store.
func (s *SQLStore) CountComponents(ctx context.Context, orgID, pageID uuid.UUID) (int, error) {
	n, err := s.q.CountStatusComponents(ctx, gen.CountStatusComponentsParams{OrgID: orgID, PageID: pageID})
	if err != nil {
		return 0, fmt.Errorf("count status components: %w", err)
	}
	return int(n), nil
}

// CreateComponent implements Store.
func (s *SQLStore) CreateComponent(ctx context.Context, c Component) (Component, error) {
	host, group, key := targetColumns(c.Target)
	_, err := s.q.CreateStatusComponent(ctx, gen.CreateStatusComponentParams{
		ID: c.ID, OrgID: c.OrgID, PageID: c.PageID, SectionID: db.NullUUID(c.SectionID),
		DisplayName: c.DisplayName, Description: c.Description, TargetKind: string(c.Target.Kind),
		HostID: host, GroupID: group, CheckKey: key, Item: c.Target.Item,
	})
	if err := componentWriteErr("create status component", err); err != nil {
		return Component{}, err
	}
	return s.GetComponent(ctx, c.OrgID, c.PageID, c.ID)
}

// ListComponents implements Store.
func (s *SQLStore) ListComponents(ctx context.Context, orgID, pageID uuid.UUID) ([]Component, error) {
	rows, err := s.q.ListStatusComponents(ctx, gen.ListStatusComponentsParams{OrgID: orgID, PageID: pageID})
	if err != nil {
		return nil, fmt.Errorf("list status components: %w", err)
	}
	out := make([]Component, len(rows))
	for i, r := range rows {
		out[i] = componentFrom(r.StatusComponent, r.HostName, r.GroupName)
	}
	return out, nil
}

// GetComponent implements Store.
func (s *SQLStore) GetComponent(ctx context.Context, orgID, pageID, id uuid.UUID) (Component, error) {
	r, err := s.q.GetStatusComponent(ctx, gen.GetStatusComponentParams{OrgID: orgID, PageID: pageID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return Component{}, ErrNotFound
	}
	if err != nil {
		return Component{}, fmt.Errorf("get status component: %w", err)
	}
	return componentFrom(r.StatusComponent, r.HostName, r.GroupName), nil
}

// UpdateComponent implements Store.
func (s *SQLStore) UpdateComponent(ctx context.Context, c Component) (Component, error) {
	host, group, key := targetColumns(c.Target)
	n, err := s.q.UpdateStatusComponent(ctx, gen.UpdateStatusComponentParams{
		OrgID: c.OrgID, PageID: c.PageID, ID: c.ID, SectionID: db.NullUUID(c.SectionID),
		DisplayName: c.DisplayName, Description: c.Description, TargetKind: string(c.Target.Kind),
		HostID: host, GroupID: group, CheckKey: key, Item: c.Target.Item,
	})
	if err := componentWriteErr("update status component", err); err != nil {
		return Component{}, err
	}
	if n == 0 {
		return Component{}, ErrNotFound
	}
	return s.GetComponent(ctx, c.OrgID, c.PageID, c.ID)
}

// DeleteComponent implements Store.
func (s *SQLStore) DeleteComponent(ctx context.Context, orgID, pageID, id uuid.UUID) error {
	n, err := s.q.DeleteStatusComponent(ctx, gen.DeleteStatusComponentParams{OrgID: orgID, PageID: pageID, ID: id})
	return affected("delete status component", n, err)
}

// SetComponentPosition implements Store.
func (s *SQLStore) SetComponentPosition(ctx context.Context, orgID, pageID, id uuid.UUID, pos int) error {
	if err := s.q.SetStatusComponentPosition(ctx, gen.SetStatusComponentPositionParams{
		OrgID: orgID, PageID: pageID, ID: id, Position: int32(pos), //nolint:gosec // bounded by MaxComponentsPerPage
	}); err != nil {
		return fmt.Errorf("position status component: %w", err)
	}
	return nil
}

// ComponentsForHost implements Store.
func (s *SQLStore) ComponentsForHost(ctx context.Context, orgID, hostID uuid.UUID) ([]Placement, error) {
	rows, err := s.q.ListStatusComponentsForHost(ctx, gen.ListStatusComponentsForHostParams{OrgID: orgID, HostID: db.NullUUIDUnlessNil(hostID)})
	if err != nil {
		return nil, fmt.Errorf("list status components of host: %w", err)
	}
	out := make([]Placement, len(rows))
	for i, r := range rows {
		out[i] = Placement{Component: componentFrom(r.StatusComponent, "", ""), PageName: r.PageName, SectionTitle: r.SectionTitle}
	}
	return out, nil
}

// ComponentsForGroup implements Store.
func (s *SQLStore) ComponentsForGroup(ctx context.Context, orgID, groupID uuid.UUID) ([]Placement, error) {
	rows, err := s.q.ListStatusComponentsForGroup(ctx, gen.ListStatusComponentsForGroupParams{OrgID: orgID, GroupID: db.NullUUIDUnlessNil(groupID)})
	if err != nil {
		return nil, fmt.Errorf("list status components of group: %w", err)
	}
	out := make([]Placement, len(rows))
	for i, r := range rows {
		out[i] = Placement{Component: componentFrom(r.StatusComponent, "", ""), PageName: r.PageName, SectionTitle: r.SectionTitle}
	}
	return out, nil
}

// TargetHost implements Store.
func (s *SQLStore) TargetHost(ctx context.Context, orgID, hostID uuid.UUID) (string, bool, error) {
	r, err := s.q.GetStatusTargetHost(ctx, gen.GetStatusTargetHostParams{OrgID: orgID, ID: hostID})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, ErrNotFound
	}
	if err != nil {
		return "", false, fmt.Errorf("read target host: %w", err)
	}
	return r.Name, r.Kind == "server", nil
}

// TargetGroup implements Store.
func (s *SQLStore) TargetGroup(ctx context.Context, orgID, groupID uuid.UUID) (string, error) {
	name, err := s.q.GetStatusTargetGroup(ctx, gen.GetStatusTargetGroupParams{OrgID: orgID, ID: groupID})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("read target group: %w", err)
	}
	return name, nil
}

// HostStates implements StateReader.
func (s *SQLStore) HostStates(ctx context.Context, orgID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]HostState, error) {
	out := make(map[uuid.UUID]HostState, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.q.ListStatusHostStates(ctx, gen.ListStatusHostStatesParams{OrgID: orgID, HostIds: ids})
	if err != nil {
		return nil, fmt.Errorf("read host states: %w", err)
	}
	for _, r := range rows {
		out[r.ID] = HostState{Server: r.Kind == "server", State: r.State}
	}
	return out, nil
}

// CheckStates implements StateReader.
func (s *SQLStore) CheckStates(ctx context.Context, orgID uuid.UUID, hostIDs []uuid.UUID, checkKeys []string) ([]CheckTuple, error) {
	if len(hostIDs) == 0 || len(checkKeys) == 0 {
		return nil, nil
	}
	rows, err := s.q.ListStatusCheckStates(ctx, gen.ListStatusCheckStatesParams{OrgID: orgID, HostIds: hostIDs, CheckKeys: checkKeys})
	if err != nil {
		return nil, fmt.Errorf("read check states: %w", err)
	}
	out := make([]CheckTuple, len(rows))
	for i, r := range rows {
		out[i] = CheckTuple{HostID: r.HostID, CheckKey: r.CheckKey, Item: r.Item, State: r.State}
	}
	return out, nil
}

// targetColumns spreads a target over the table's columns.
func targetColumns(t Target) (host, group pgtype.UUID, key *string) {
	switch t.Kind {
	case TargetHost:
		return db.NullUUIDUnlessNil(t.HostID), pgtype.UUID{}, nil
	case TargetGroup:
		return pgtype.UUID{}, db.NullUUIDUnlessNil(t.GroupID), nil
	}
	k := t.CheckKey
	return db.NullUUIDUnlessNil(t.HostID), pgtype.UUID{}, &k
}

// The foreign keys of status_components, by the names migration 00160
// gives them.
const (
	fkComponentPage    = "status_components_page_fkey"
	fkComponentSection = "status_components_section_fkey"
	fkComponentHost    = "status_components_host_fkey"
	fkComponentGroup   = "status_components_group_fkey"
)

// componentWriteErr maps a component write's constraint failures by the
// constraint's exact name: a section that is not on the page, a target
// deleted since it was checked, or the page itself gone.
func componentWriteErr(op string, err error) error {
	if err == nil {
		return nil
	}
	if db.IsForeignKeyViolation(err) {
		switch db.ConstraintName(err) {
		case fkComponentSection:
			return invalid("the section is not on this page")
		case fkComponentHost, fkComponentGroup:
			return invalid("the target no longer exists")
		case fkComponentPage:
			return ErrNotFound
		}
	}
	return fmt.Errorf("%s: %w", op, err)
}

func affected(op string, n int64, err error) error {
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func pageFrom(r gen.StatusPage, components int32, logoHash string) Page {
	// The column's CHECK keeps an object; anything else reads as no
	// overrides rather than hiding the page.
	var labels Labels
	_ = labels.UnmarshalJSON(r.Labels)
	return Page{
		ID: r.ID, OrgID: r.OrgID, Slug: r.Slug, Name: r.Name, Description: r.Description, Published: r.Published,
		Language: r.Language, Timezone: r.Timezone, ComponentCount: int(components),
		AccentColor: r.AccentColor, Labels: labels, Indexable: r.Indexable, LogoHash: logoHash,
		SubscriptionsEnabled: r.SubscriptionsEnabled, PrivacyURL: r.PrivacyUrl,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func sectionFrom(r gen.StatusPageSection) Section {
	return Section{ID: r.ID, PageID: r.PageID, Title: r.Title, Position: int(r.Position)}
}

func componentFrom(r gen.StatusComponent, hostName, groupName string) Component {
	t := Target{Kind: TargetKind(r.TargetKind), HostID: db.UUIDOrNil(r.HostID), GroupID: db.UUIDOrNil(r.GroupID), Item: r.Item}
	if r.CheckKey != nil {
		t.CheckKey = *r.CheckKey
	}
	return Component{
		ID: r.ID, OrgID: r.OrgID, PageID: r.PageID, SectionID: db.UUIDPtr(r.SectionID), DisplayName: r.DisplayName,
		Description: r.Description, Position: int(r.Position), Target: t, HostName: hostName, GroupName: groupName,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}
