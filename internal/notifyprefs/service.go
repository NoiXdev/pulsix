package notifyprefs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/tenancy"
)

var (
	// ErrInvalid is wrapped with the reason a write was refused.
	ErrInvalid = errors.New("invalid notification setting")
	// ErrUnavailable: the delivery kind is not delivered by this
	// installation (yet), so its cells cannot be set (plan R4).
	ErrUnavailable = errors.New("delivery kind not available")
	// ErrNotFound: the organization or group is not one of the person's.
	ErrNotFound = errors.New("not found")
)

// Membership is one of the person's organizations with what decides the
// events offered there.
type Membership struct {
	OrgID      uuid.UUID
	Slug, Name string
	Role       tenancy.Role
	Extras     []tenancy.Permission
}

// Allows reports whether the membership may get e.
func (m Membership) Allows(e Event) bool { return Allowed(e, m.Role, m.Extras) }

// Group is a monitoring group a person can scope cells to.
type Group struct {
	ID, OrgID uuid.UUID
	Name      string
	Priority  int
}

// Store is the service's storage (SQLStore).
type Store interface {
	// ForUser is every rule that can decide for user: installation, the
	// person's own layers and the defaults of the person's organizations.
	ForUser(ctx context.Context, user uuid.UUID) ([]Rule, error)
	Memberships(ctx context.Context, user uuid.UUID) ([]Membership, error)
	Groups(ctx context.Context, orgIDs []uuid.UUID) ([]Group, error)
	// Group is ErrNotFound when org has no such group.
	Group(ctx context.Context, org, id uuid.UUID) (Group, error)
	Put(ctx context.Context, r Rule) error
	Delete(ctx context.Context, layer Layer, org, user, group uuid.UUID, c Cell) error
	// SeedInstallation writes the installation rows that are missing.
	SeedInstallation(ctx context.Context, rules []Rule) error
	// Defaults is the installation's rows and, unless org is uuid.Nil,
	// that organization's default rows (backlog 4.44d).
	Defaults(ctx context.Context, org uuid.UUID) ([]Rule, error)
}

// Service reads and writes the matrix.
type Service struct {
	store     Store
	available []Kind
	// ready says, per kind, whether it can deliver now (4.44b R6).
	ready map[Kind]Readiness
}

// NewService wires the service; available are the delivery kinds this
// installation delivers (only those are shown and settable).
func NewService(store Store, available ...Kind) *Service {
	return &Service{store: store, available: available}
}

// Available reports whether k is delivered.
func (s *Service) Available(k Kind) bool { return slices.Contains(s.available, k) }

// Value is a cell's setting at one layer.
type Value string

// The three values a cell can hold (spec "A cell is on, off or inherit").
const (
	ValueOn      Value = "on"
	ValueOff     Value = "off"
	ValueInherit Value = "inherit"
)

// Scope is where a person writes: across all organizations (LayerUser),
// one organization (LayerUserOrg) or one monitoring group (LayerUserGroup).
type Scope struct {
	Layer          Layer
	OrgID, GroupID uuid.UUID
}

// CellView is one cell as the settings page shows it.
type CellView struct {
	Cell      Cell
	Value     Value
	Effective bool
	Source    Source
}

// ScopeView is the matrix of one scope: the events offered there and a
// cell per offered event and available kind.
type ScopeView struct {
	Scope  Scope
	Group  *Group
	Events []Event
	Cells  []CellView
}

// OrgView is one organization's scope and its monitoring groups' scopes
// (only where the person reads alerts).
type OrgView struct {
	Membership Membership
	Scope      ScopeView
	Groups     []ScopeView
}

// KindInfo is a column, whether it is delivered, and whether it can
// deliver now (Ready: e-mail needs the installation's mail settings).
type KindInfo struct {
	Kind      Kind
	Available bool
	Ready     bool
}

// Document is everything the person's settings page shows.
type Document struct {
	Kinds  []KindInfo
	Person ScopeView
	Orgs   []OrgView
}

// Document builds user's settings document: the person scope offers every
// event some organization allows; each organization scope the events its
// role allows; each group scope the alert rows, for organizations where
// the person reads alerts.
func (s *Service) Document(ctx context.Context, user uuid.UUID) (Document, error) {
	ms, err := s.store.Memberships(ctx, user)
	if err != nil {
		return Document{}, fmt.Errorf("read memberships: %w", err)
	}
	rules, err := s.store.ForUser(ctx, user)
	if err != nil {
		return Document{}, fmt.Errorf("read notification settings: %w", err)
	}
	p := NewPrefs(rules)
	var readers []uuid.UUID
	for _, m := range ms {
		if m.Allows(EventAlertCritical) {
			readers = append(readers, m.OrgID)
		}
	}
	var groups []Group
	if len(readers) > 0 {
		if groups, err = s.store.Groups(ctx, readers); err != nil {
			return Document{}, fmt.Errorf("read monitoring groups: %w", err)
		}
	}
	doc := Document{}
	for _, k := range Kinds() {
		info := KindInfo{Kind: k, Available: s.Available(k)}
		if info.Available {
			// A kind whose readiness cannot be read is shown as not
			// ready, as the pass treats it, rather than taking the whole
			// page down (4.44b fix round 1, F4); SetCell still refuses on.
			ready, rerr := s.Ready(ctx, k)
			if rerr != nil {
				slog.WarnContext(ctx, "personal notification settings: delivery kind readiness unreadable, shown as not ready", "kind", string(k), "err", rerr)
			}
			info.Ready = ready && rerr == nil
		}
		doc.Kinds = append(doc.Kinds, info)
	}
	var anywhere []Event
	for _, e := range Events() {
		for _, m := range ms {
			if m.Allows(e) {
				anywhere = append(anywhere, e)
				break
			}
		}
	}
	doc.Person = s.view(p, user, Scope{Layer: LayerUser}, nil, anywhere)
	for _, m := range ms {
		ov := OrgView{Membership: m}
		var offered, alertRows []Event
		for _, e := range Events() {
			if m.Allows(e) {
				offered = append(offered, e)
				if e.AlertRow() {
					alertRows = append(alertRows, e)
				}
			}
		}
		ov.Scope = s.view(p, user, Scope{Layer: LayerUserOrg, OrgID: m.OrgID}, nil, offered)
		for i := range groups {
			if g := groups[i]; g.OrgID == m.OrgID && len(alertRows) > 0 {
				ov.Groups = append(ov.Groups, s.view(p, user, Scope{Layer: LayerUserGroup, OrgID: m.OrgID, GroupID: g.ID}, &g, alertRows))
			}
		}
		doc.Orgs = append(doc.Orgs, ov)
	}
	return doc, nil
}

// view is one scope's cells: the stored value there and the effective
// value with its source, as the scope sees it (a group scope as a host in
// only that group).
func (s *Service) view(p *Prefs, user uuid.UUID, sc Scope, g *Group, offered []Event) ScopeView {
	v := ScopeView{Scope: sc, Group: g, Events: offered}
	var groups []GroupRef
	if g != nil {
		groups = []GroupRef{{ID: g.ID, Priority: g.Priority}}
	}
	for _, e := range offered {
		for _, k := range s.available {
			c := Cell{e, k}
			val := ValueInherit
			if on, set := p.Stored(sc.Layer, user, sc.OrgID, sc.GroupID, c); set {
				val = valueOf(on)
			}
			eff, src := p.Effective(user, sc.OrgID, groups, c)
			v.Cells = append(v.Cells, CellView{Cell: c, Value: val, Effective: eff, Source: src})
		}
	}
	return v
}

func valueOf(on bool) Value {
	if on {
		return ValueOn
	}
	return ValueOff
}

// SetCell writes one of user's own cells: v on or off stores it, inherit
// removes it. The cell must be valid and its kind available; the scope's
// organization must be the person's and allow the event there (the
// person scope: in some organization); a group scope takes alert rows of
// an existing group of that organization only.
func (s *Service) SetCell(ctx context.Context, user uuid.UUID, sc Scope, c Cell, v Value) error {
	if err := s.checkCell(c, v); err != nil {
		return err
	}
	if err := s.checkReady(ctx, c, v); err != nil {
		return err
	}
	ms, err := s.store.Memberships(ctx, user)
	if err != nil {
		return fmt.Errorf("read memberships: %w", err)
	}
	r := Rule{Layer: sc.Layer, UserID: user, Cell: c, Enabled: v == ValueOn}
	switch sc.Layer {
	case LayerUser:
		if !slices.ContainsFunc(ms, func(m Membership) bool { return m.Allows(c.Event) }) {
			return fmt.Errorf("%w: %s is not offered to you", ErrInvalid, c.Event)
		}
	case LayerUserOrg, LayerUserGroup:
		i := slices.IndexFunc(ms, func(m Membership) bool { return m.OrgID == sc.OrgID })
		if i < 0 {
			return ErrNotFound
		}
		if !ms[i].Allows(c.Event) {
			return fmt.Errorf("%w: %s is not offered to you in this organization", ErrInvalid, c.Event)
		}
		r.OrgID = sc.OrgID
		if sc.Layer == LayerUserGroup {
			if !c.Event.AlertRow() {
				return fmt.Errorf("%w: only alert rows can be set per monitoring group", ErrInvalid)
			}
			if _, err := s.store.Group(ctx, sc.OrgID, sc.GroupID); err != nil {
				return err
			}
			r.GroupID = sc.GroupID
		}
	default:
		return fmt.Errorf("%w: a person cannot write the %s layer", ErrInvalid, sc.Layer)
	}
	return s.write(ctx, r, v)
}

// SetOrgDefault writes an organization's default for c (plan 4's page;
// the caller checks the permission). inherit removes it.
func (s *Service) SetOrgDefault(ctx context.Context, org uuid.UUID, c Cell, v Value) error {
	if err := s.checkCell(c, v); err != nil {
		return err
	}
	return s.write(ctx, Rule{Layer: LayerOrg, OrgID: org, Cell: c, Enabled: v == ValueOn}, v)
}

// SetInstallationDefault writes the installation's default for c (plan
// 4's page). The base layer has no inherit.
func (s *Service) SetInstallationDefault(ctx context.Context, c Cell, enabled bool) error {
	if err := s.checkCell(c, valueOf(enabled)); err != nil {
		return err
	}
	return s.store.Put(ctx, Rule{Layer: LayerInstallation, Cell: c, Enabled: enabled})
}

// SeedInstallation writes the spec's defaults for every installation cell
// that has no row yet; a cell already stored keeps its value. Run at
// manager start (plan R2).
func (s *Service) SeedInstallation(ctx context.Context) error {
	var rules []Rule
	for _, e := range Events() {
		for _, k := range Kinds() {
			c := Cell{e, k}
			rules = append(rules, Rule{Layer: LayerInstallation, Cell: c, Enabled: Default(c)})
		}
	}
	return s.store.SeedInstallation(ctx, rules)
}

func (s *Service) checkCell(c Cell, v Value) error {
	if !c.Event.Valid() || !c.Kind.Valid() {
		return fmt.Errorf("%w: unknown cell %s/%s", ErrInvalid, c.Event, c.Kind)
	}
	switch v {
	case ValueOn, ValueOff, ValueInherit:
	default:
		return fmt.Errorf("%w: value %q", ErrInvalid, v)
	}
	if !s.Available(c.Kind) {
		return fmt.Errorf("%w: %s", ErrUnavailable, c.Kind)
	}
	return nil
}

func (s *Service) write(ctx context.Context, r Rule, v Value) error {
	if v == ValueInherit {
		return s.store.Delete(ctx, r.Layer, r.OrgID, r.UserID, r.GroupID, r.Cell)
	}
	return s.store.Put(ctx, r)
}
