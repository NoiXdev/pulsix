package incidents

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/google/uuid"
)

// Store persists incidents (org-scoped). Writes that read before they
// write run inside InTx after Lock.
type Store interface {
	InTx(ctx context.Context, orgID uuid.UUID, fn func(ctx context.Context) error) error
	// Lock locks the incident until the transaction ends; ErrNotFound
	// when the organization has none with id.
	Lock(ctx context.Context, orgID, id uuid.UUID) error

	// Create writes the incident row; ErrInvalidInput for an alert that
	// is not the organization's.
	Create(ctx context.Context, inc Incident) error
	// Get reads one incident with its pages, components and updates.
	Get(ctx context.Context, orgID, id uuid.UUID) (Incident, error)
	// List reads incidents with their pages and components, without
	// updates.
	List(ctx context.Context, orgID uuid.UUID, f Filter, limit int) ([]Incident, error)
	SetSettings(ctx context.Context, orgID, id uuid.UUID, title string, impact Impact, at time.Time) error
	SetStatus(ctx context.Context, orgID, id uuid.UUID, status Status, resolvedAt *time.Time, at time.Time) error
	Delete(ctx context.Context, orgID, id uuid.UUID) error
	// SetLinks replaces the incident's pages and components; a page it
	// keeps keeps its link time, a new one is linked at at (status page
	// subscriptions, fix round 1, M2);
	// ErrInvalidInput for a page or component that is not the
	// organization's.
	SetLinks(ctx context.Context, orgID, id uuid.UUID, pages, components []uuid.UUID, at time.Time) error
	// ComponentPages maps each of the organization's components among ids
	// to its page; unknown ids are absent.
	ComponentPages(ctx context.Context, orgID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]uuid.UUID, error)

	InsertUpdate(ctx context.Context, orgID uuid.UUID, u Update) error
	// Updates reads the incidents' updates, oldest first, by incident.
	Updates(ctx context.Context, orgID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID][]Update, error)
	EditUpdate(ctx context.Context, orgID uuid.UUID, u Update) error
	DeleteUpdate(ctx context.Context, orgID, incidentID, id uuid.UUID) error

	// ComponentsForTargets lists the components whose target is one of
	// hosts (as a host or check component) or one of groups, in page
	// order.
	ComponentsForTargets(ctx context.Context, orgID uuid.UUID, hosts, groups []uuid.UUID) ([]ComponentRef, error)
	// AlertHost is the alert's host, nil for an alert without one (a
	// cluster's); ErrNotFound for an alert the organization does not
	// have.
	AlertHost(ctx context.Context, orgID, alertID uuid.UUID) (*uuid.UUID, error)
	// PageIncidents reads what a public page shows, within q's bounds.
	PageIncidents(ctx context.Context, orgID, pageID uuid.UUID, q PageQuery) (PageRead, error)
}

// Membership is the monitoring groups' membership (backlog 4.1),
// adapted from internal/checks in internal/app.
type Membership interface {
	// GroupsForHost lists the monitoring groups the host is a member of.
	GroupsForHost(ctx context.Context, orgID, hostID uuid.UUID) ([]uuid.UUID, error)
	// GroupMembers lists the group's hosts; ErrNotFound for a group the
	// organization does not have.
	GroupMembers(ctx context.Context, orgID, groupID uuid.UUID) ([]uuid.UUID, error)
}

// Service manages incidents.
type Service struct {
	store   Store
	members Membership
	now     func() time.Time
	rand    io.Reader
}

// Option customizes a Service.
type Option func(*Service)

// WithClock injects the clock incidents and updates are stamped with.
func WithClock(now func() time.Time) Option { return func(s *Service) { s.now = now } }

// WithRand injects the entropy ids are drawn from.
func WithRand(r io.Reader) Option { return func(s *Service) { s.rand = r } }

// NewService wires the service.
func NewService(store Store, members Membership, opts ...Option) *Service {
	s := &Service{store: store, members: members, now: time.Now, rand: rand.Reader}
	for _, o := range opts {
		o(s)
	}
	return s
}

func (s *Service) newID() uuid.UUID {
	id, err := uuid.NewV7FromReader(s.rand)
	if err != nil {
		panic(err) //nolint:forbidigo // entropy failure is unrecoverable, like uuid.Must
	}
	return id
}

// stamp is now as Postgres keeps it (microseconds), so a time read back
// equals the one written.
func (s *Service) stamp() time.Time { return s.now().UTC().Truncate(time.Microsecond) }

// List lists the organization's incidents: open first, then newest
// first, at most MaxListed.
func (s *Service) List(ctx context.Context, orgID uuid.UUID, f Filter) ([]Incident, error) {
	if err := normalizeFilter(f); err != nil {
		return nil, err
	}
	return s.store.List(ctx, orgID, f, MaxListed)
}

// Get reads one incident with its updates.
func (s *Service) Get(ctx context.Context, orgID, id uuid.UUID) (Incident, error) {
	return s.store.Get(ctx, orgID, id)
}

// Create opens an incident with its first update, pages and components.
func (s *Service) Create(ctx context.Context, orgID uuid.UUID, by *uuid.UUID, in Input) (Incident, error) {
	in, err := normalizeInput(in)
	if err != nil {
		return Incident{}, err
	}
	at := s.stamp()
	inc := Incident{ID: s.newID(), OrgID: orgID, Title: in.Title, Impact: in.Impact, Status: in.Status, AlertID: in.AlertID, CreatedBy: by, CreatedAt: at, UpdatedAt: at}
	if in.Status == StatusResolved {
		inc.ResolvedAt = &at
	}
	err = s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.checkComponents(ctx, orgID, in.PageIDs, in.ComponentIDs); err != nil {
			return err
		}
		if err := s.store.Create(ctx, inc); err != nil {
			return err
		}
		if err := s.store.InsertUpdate(ctx, orgID, Update{ID: s.newID(), IncidentID: inc.ID, Status: in.Status, Body: in.Body, CreatedAt: at, CreatedBy: by}); err != nil {
			return err
		}
		return s.store.SetLinks(ctx, orgID, inc.ID, in.PageIDs, in.ComponentIDs, at)
	})
	if err != nil {
		return Incident{}, err
	}
	return s.store.Get(ctx, orgID, inc.ID)
}

// checkComponents is the spec's rule that an affected component sits on
// one of the incident's pages (plan R5, R6).
func (s *Service) checkComponents(ctx context.Context, orgID uuid.UUID, pages, components []uuid.UUID) error {
	if len(components) == 0 {
		return nil
	}
	on, err := s.store.ComponentPages(ctx, orgID, components)
	if err != nil {
		return err
	}
	for _, c := range components {
		page, ok := on[c]
		if !ok {
			return invalid("a component does not exist")
		}
		if !slices.Contains(pages, page) {
			return invalid("an affected component must be on one of the incident's status pages")
		}
	}
	return nil
}

// Update changes an incident's title, impact, pages and components, and
// returns it before and after.
func (s *Service) Update(ctx context.Context, orgID, id uuid.UUID, in Settings) (after, before Incident, err error) {
	in, err = normalizeSettings(in)
	if err != nil {
		return Incident{}, Incident{}, err
	}
	err = s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.store.Lock(ctx, orgID, id); err != nil {
			return err
		}
		if before, err = s.store.Get(ctx, orgID, id); err != nil {
			return err
		}
		if err := s.checkComponents(ctx, orgID, in.PageIDs, in.ComponentIDs); err != nil {
			return err
		}
		at := s.stamp()
		if err := s.store.SetSettings(ctx, orgID, id, in.Title, in.Impact, at); err != nil {
			return err
		}
		return s.store.SetLinks(ctx, orgID, id, in.PageIDs, in.ComponentIDs, at)
	})
	if err != nil {
		return Incident{}, Incident{}, err
	}
	after, err = s.store.Get(ctx, orgID, id)
	return after, before, err
}

// Delete deletes an incident with its updates and links (plan R13). It
// reads and deletes under the incident's lock, so what it returns is
// what was deleted (fix round 1, finding 9).
func (s *Service) Delete(ctx context.Context, orgID, id uuid.UUID) (Incident, error) {
	var inc Incident
	err := s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.store.Lock(ctx, orgID, id); err != nil {
			return err
		}
		var err error
		if inc, err = s.store.Get(ctx, orgID, id); err != nil {
			return err
		}
		return s.store.Delete(ctx, orgID, id)
	})
	if err != nil {
		return Incident{}, err
	}
	return inc, nil
}

// PostUpdate adds an update; the incident takes its status (plan R3).
func (s *Service) PostUpdate(ctx context.Context, orgID, id uuid.UUID, by *uuid.UUID, status Status, body string) (Incident, Update, error) {
	if err := normalizeStatus(status); err != nil {
		return Incident{}, Update{}, err
	}
	body, err := normalizeBody(body)
	if err != nil {
		return Incident{}, Update{}, err
	}
	u := Update{ID: s.newID(), IncidentID: id, Status: status, Body: body, CreatedBy: by}
	err = s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.store.Lock(ctx, orgID, id); err != nil {
			return err
		}
		all, err := s.store.Updates(ctx, orgID, []uuid.UUID{id})
		if err != nil {
			return err
		}
		list := all[id]
		if len(list) >= MaxUpdates {
			return invalid("an incident has at most %d updates", MaxUpdates)
		}
		// Stamped under the lock and after the newest update, so a
		// manager whose clock lags cannot post before the opening update
		// (fix round 1, finding 4).
		u.CreatedAt = s.stamp()
		if n := len(list); n > 0 && !u.CreatedAt.After(list[n-1].CreatedAt) {
			u.CreatedAt = list[n-1].CreatedAt.Add(time.Microsecond)
		}
		if err := s.store.InsertUpdate(ctx, orgID, u); err != nil {
			return err
		}
		return s.settle(ctx, orgID, id, u.CreatedAt)
	})
	if err != nil {
		return Incident{}, Update{}, err
	}
	inc, err := s.store.Get(ctx, orgID, id)
	return inc, u, err
}

// settle sets the incident's status and resolution time from its updates
// (plan R3), inside the caller's transaction.
func (s *Service) settle(ctx context.Context, orgID, id uuid.UUID, at time.Time) error {
	all, err := s.store.Updates(ctx, orgID, []uuid.UUID{id})
	if err != nil {
		return err
	}
	status, resolved := statusOf(all[id])
	return s.store.SetStatus(ctx, orgID, id, status, resolved, at)
}

// EditUpdate replaces an update's body; its time and status stay (plan
// R4). It returns the update before the edit.
func (s *Service) EditUpdate(ctx context.Context, orgID, id, updateID uuid.UUID, by *uuid.UUID, body string) (after, before Update, err error) {
	body, err = normalizeBody(body)
	if err != nil {
		return Update{}, Update{}, err
	}
	err = s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.store.Lock(ctx, orgID, id); err != nil {
			return err
		}
		if before, err = s.findUpdate(ctx, orgID, id, updateID); err != nil {
			return err
		}
		at := s.stamp()
		after = before
		after.Body, after.EditedAt, after.EditedBy = body, &at, by
		return s.store.EditUpdate(ctx, orgID, after)
	})
	return after, before, err
}

func (s *Service) findUpdate(ctx context.Context, orgID, id, updateID uuid.UUID) (Update, error) {
	all, err := s.store.Updates(ctx, orgID, []uuid.UUID{id})
	if err != nil {
		return Update{}, err
	}
	for _, u := range all[id] {
		if u.ID == updateID {
			return u, nil
		}
	}
	return Update{}, ErrNotFound
}

// DeleteUpdate deletes an update other than the first (plan R4); the
// incident takes the status of the newest that remains.
func (s *Service) DeleteUpdate(ctx context.Context, orgID, id, updateID uuid.UUID) (Update, error) {
	var gone Update
	err := s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.store.Lock(ctx, orgID, id); err != nil {
			return err
		}
		all, err := s.store.Updates(ctx, orgID, []uuid.UUID{id})
		if err != nil {
			return err
		}
		list := all[id]
		i := slices.IndexFunc(list, func(u Update) bool { return u.ID == updateID })
		switch {
		case i < 0:
			return ErrNotFound
		case i == 0:
			return invalid("the first update cannot be deleted; delete the incident instead")
		}
		gone = list[i]
		if err := s.store.DeleteUpdate(ctx, orgID, id, updateID); err != nil {
			return err
		}
		return s.settle(ctx, orgID, id, s.stamp())
	})
	return gone, err
}

// Suggest is the prefill for an incident started from exactly one of a
// host, a monitoring group or an alert (plan R8).
func (s *Service) Suggest(ctx context.Context, orgID uuid.UUID, hostID, groupID, alertID *uuid.UUID) (Suggestion, error) {
	given := 0
	for _, p := range []*uuid.UUID{hostID, groupID, alertID} {
		if p != nil {
			given++
		}
	}
	if given != 1 {
		return Suggestion{}, invalid("name exactly one of a host, a monitoring group or an alert")
	}
	var hosts, groups []uuid.UUID
	switch {
	case alertID != nil:
		h, err := s.store.AlertHost(ctx, orgID, *alertID)
		if err != nil {
			return Suggestion{}, err
		}
		if h == nil {
			return Suggestion{}, nil
		}
		hostID = h
		fallthrough
	case hostID != nil:
		hosts = []uuid.UUID{*hostID}
		var err error
		if groups, err = s.members.GroupsForHost(ctx, orgID, *hostID); err != nil {
			return Suggestion{}, fmt.Errorf("groups of host: %w", err)
		}
	default:
		groups = []uuid.UUID{*groupID}
		var err error
		if hosts, err = s.members.GroupMembers(ctx, orgID, *groupID); err != nil {
			return Suggestion{}, err
		}
	}
	comps, err := s.store.ComponentsForTargets(ctx, orgID, hosts, groups)
	if err != nil {
		return Suggestion{}, err
	}
	var out Suggestion
	for _, c := range comps {
		if !slices.Contains(out.ComponentIDs, c.ID) {
			out.ComponentIDs = append(out.ComponentIDs, c.ID)
		}
		if !slices.Contains(out.PageIDs, c.PageID) {
			out.PageIDs = append(out.PageIDs, c.PageID)
		}
	}
	return out, nil
}

// PageIncidents is the public page's read (plan R9-R12): at most
// MaxShownOpen open and MaxShownPast incidents resolved in the last
// PastIncidentDays days, the impacts and affected components of every
// open one, the newest MaxShownUpdates updates of each listed incident
// (ruling R29), and the newest MaxTimelineIncidents incidents of the page's
// components open some time since since, for the tooltips (fix round 1,
// finding 2). Call it scoped to the organization.
func (s *Service) PageIncidents(ctx context.Context, orgID, pageID uuid.UUID, since time.Time) (PageRead, error) {
	return s.store.PageIncidents(ctx, orgID, pageID, PageQuery{
		PastSince: s.now().Add(-PastIncidentDays * 24 * time.Hour), TimelineSince: since,
		MaxOpen: MaxShownOpen, MaxPast: MaxShownPast, MaxTimeline: MaxTimelineIncidents, MaxUpdates: MaxShownUpdates,
	})
}
