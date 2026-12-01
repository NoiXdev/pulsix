package statuspages

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"
)

// Store persists pages, sections and components (org-scoped). Writes that
// count or renumber run inside InTx after LockPage.
type Store interface {
	InTx(ctx context.Context, orgID uuid.UUID, fn func(ctx context.Context) error) error
	// LockPage locks the page row until the transaction ends; ErrNotFound
	// when the organization has no such page.
	LockPage(ctx context.Context, orgID, pageID uuid.UUID) error

	// LockPages serialises the organization's page creates until the
	// transaction ends, so the page limit holds under concurrency.
	LockPages(ctx context.Context, orgID uuid.UUID) error
	CountPages(ctx context.Context, orgID uuid.UUID) (int, error)
	// CreatePage and UpdatePage return ErrSlugTaken for a slug any page of
	// the installation has.
	CreatePage(ctx context.Context, p Page) (Page, error)
	ListPages(ctx context.Context, orgID uuid.UUID) ([]Page, error)
	GetPage(ctx context.Context, orgID, id uuid.UUID) (Page, error)
	UpdatePage(ctx context.Context, p Page) (Page, error)
	DeletePage(ctx context.Context, orgID, id uuid.UUID) error

	CountSections(ctx context.Context, orgID, pageID uuid.UUID) (int, error)
	CreateSection(ctx context.Context, orgID uuid.UUID, s Section) (Section, error)
	ListSections(ctx context.Context, orgID, pageID uuid.UUID) ([]Section, error)
	UpdateSection(ctx context.Context, orgID uuid.UUID, s Section) (Section, error)
	DeleteSection(ctx context.Context, orgID, pageID, id uuid.UUID) error
	SetSectionPosition(ctx context.Context, orgID, pageID, id uuid.UUID, pos int) error

	CountComponents(ctx context.Context, orgID, pageID uuid.UUID) (int, error)
	// CreateComponent and UpdateComponent return ErrInvalidInput for a
	// section of another page or a target that vanished meanwhile.
	CreateComponent(ctx context.Context, c Component) (Component, error)
	ListComponents(ctx context.Context, orgID, pageID uuid.UUID) ([]Component, error)
	GetComponent(ctx context.Context, orgID, pageID, id uuid.UUID) (Component, error)
	UpdateComponent(ctx context.Context, c Component) (Component, error)
	DeleteComponent(ctx context.Context, orgID, pageID, id uuid.UUID) error
	SetComponentPosition(ctx context.Context, orgID, pageID, id uuid.UUID, pos int) error
	ComponentsForHost(ctx context.Context, orgID, hostID uuid.UUID) ([]Placement, error)
	ComponentsForGroup(ctx context.Context, orgID, groupID uuid.UUID) ([]Placement, error)

	// TargetHost reads a target host's name and whether it is a server;
	// ErrNotFound when the organization has no such host.
	TargetHost(ctx context.Context, orgID, hostID uuid.UUID) (name string, server bool, err error)
	// TargetGroup reads a monitoring group's name; ErrNotFound when the
	// organization has no such group.
	TargetGroup(ctx context.Context, orgID, groupID uuid.UUID) (string, error)

	// PublishedPage finds a published page by its slug across
	// organizations; ErrNotFound for an unknown or unpublished one.
	PublishedPage(ctx context.Context, slug string) (Page, error)
	// ComponentDays reads the components' history from the day of from
	// on, by component and day key (YYYY-MM-DD).
	ComponentDays(ctx context.Context, orgID uuid.UUID, ids []uuid.UUID, from time.Time) (map[uuid.UUID]map[string]DaySeconds, error)

	// UpdateAppearance writes a page's accent colour, labels and indexing
	// switch and stamps it (plan 5C-1).
	UpdateAppearance(ctx context.Context, p Page) error
	// SetLogo stores (or replaces) a page's logo and stamps the page;
	// ErrNotFound when the page is gone.
	SetLogo(ctx context.Context, orgID, pageID uuid.UUID, l Logo) error
	// DeleteLogo removes a page's logo and stamps the page; ErrNotFound
	// when it has none.
	DeleteLogo(ctx context.Context, orgID, pageID uuid.UUID) error
	// GetLogo reads a page's logo; ErrNotFound when it has none.
	GetLogo(ctx context.Context, orgID, pageID uuid.UUID) (Logo, error)
	// PublishedLogo reads the logo of a published page by slug across
	// organizations; ErrNotFound for an unknown or unpublished page or
	// one without a logo.
	PublishedLogo(ctx context.Context, slug string) ([]byte, error)

	// PublishedPageByDomain and PublishedLogoByDomain find what a verified
	// custom domain serves, across organizations, when it is the page
	// pageID (plan 5C-2 R9; fix round 1, I1); ErrNotFound for any other
	// domain or page and for an unpublished page.
	PublishedPageByDomain(ctx context.Context, domain string, pageID uuid.UUID) (Page, error)
	PublishedLogoByDomain(ctx context.Context, domain string, pageID uuid.UUID) ([]byte, error)
	// DomainClaims answers every custom domain verified now or given up
	// after lapsedAfter, with the page serving it or uuid.Nil while none
	// does (plan 5C-2 R10; fix round 1, C1; fix round 2, N1).
	DomainClaims(ctx context.Context, lapsedAfter time.Time) (map[string]uuid.UUID, error)
}

// Service manages status pages.
type Service struct {
	store Store
	eval  *Evaluator
	addr  Addresses
	now   func() time.Time
	rand  io.Reader
	// announce is optional: without it a public page announces nothing.
	announce Announcements
	// incidents is optional: without it a public page shows none.
	incidents Incidents
	// canMail says whether the installation can send mail; nil offers no
	// subscription form (plan 5C-3 R8).
	canMail func(ctx context.Context) bool
	// domainsChanged runs after a page and with it its custom domain is
	// deleted (plan 5C-2 fix round 1, M3).
	domainsChanged []func()
}

// OnDomainsChanged registers fn to run after a page is deleted, which
// takes its custom domain with it (plan 5C-2 fix round 1, M3). Call it
// while wiring, before the service serves requests.
func (s *Service) OnDomainsChanged(fn func()) { s.domainsChanged = append(s.domainsChanged, fn) }

// Option customizes a Service.
type Option func(*Service)

// WithClock injects the clock the preview evaluates at.
func WithClock(now func() time.Time) Option { return func(s *Service) { s.now = now } }

// WithAnnouncements wires the announced maintenance of the public pages
// (plan 5A-3).
func WithAnnouncements(a Announcements) Option { return func(s *Service) { s.announce = a } }

// WithSubscriptions lets public pages offer the subscription form while
// canMail says the installation can send mail (plan 5C-3 R8); it is asked
// once per page read.
func WithSubscriptions(canMail func(ctx context.Context) bool) Option {
	return func(s *Service) { s.canMail = canMail }
}

// WithRand injects the entropy ids are drawn from.
func WithRand(r io.Reader) Option { return func(s *Service) { s.rand = r } }

// NewService wires the service.
func NewService(store Store, eval *Evaluator, addr Addresses, opts ...Option) *Service {
	s := &Service{store: store, eval: eval, addr: addr, now: time.Now, rand: rand.Reader}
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

// Evaluator is the state function the service evaluates with: 5A-2's
// public renderer and history roll-up take it from here, so badge,
// preview and history share one function. Call States with a context
// scoped to the organization (db.WithOrgScope), so its reads run under
// row-level security.
func (s *Service) Evaluator() *Evaluator { return s.eval }

// Addresses is where pages are reached.
func (s *Service) Addresses() Addresses { return s.addr }

// ListPages lists the organization's pages by name.
func (s *Service) ListPages(ctx context.Context, orgID uuid.UUID) ([]Page, error) {
	return s.store.ListPages(ctx, orgID)
}

// GetPage reads one page.
func (s *Service) GetPage(ctx context.Context, orgID, id uuid.UUID) (Page, error) {
	return s.store.GetPage(ctx, orgID, id)
}

// CreatePage creates an unpublished page.
func (s *Service) CreatePage(ctx context.Context, orgID uuid.UUID, in PageInput) (Page, error) {
	in.Published = false
	p, err := normalizePage(in)
	if err != nil {
		return Page{}, err
	}
	p.ID, p.OrgID = s.newID(), orgID
	var out Page
	err = s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.store.LockPages(ctx, orgID); err != nil {
			return err
		}
		n, err := s.store.CountPages(ctx, orgID)
		if err != nil {
			return err
		}
		if n >= MaxPagesPerOrg {
			return invalid(fmt.Sprintf("an organization has at most %d status pages", MaxPagesPerOrg))
		}
		out, err = s.store.CreatePage(ctx, p)
		return err
	})
	return out, err
}

// UpdatePage replaces a page's settings and returns the page before and
// after, so the caller can say what changed (a publish, a new address).
func (s *Service) UpdatePage(ctx context.Context, orgID, id uuid.UUID, in PageInput) (after, before Page, err error) {
	p, err := normalizePage(in)
	if err != nil {
		return Page{}, Page{}, err
	}
	p.ID, p.OrgID = id, orgID
	err = s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.store.LockPage(ctx, orgID, id); err != nil {
			return err
		}
		if before, err = s.store.GetPage(ctx, orgID, id); err != nil {
			return err
		}
		after, err = s.store.UpdatePage(ctx, p)
		return err
	})
	return after, before, err
}

// DeletePage deletes a page with its sections and components.
func (s *Service) DeletePage(ctx context.Context, orgID, id uuid.UUID) (Page, error) {
	p, err := s.store.GetPage(ctx, orgID, id)
	if err != nil {
		return Page{}, err
	}
	if err := s.store.DeletePage(ctx, orgID, id); err != nil {
		return Page{}, err
	}
	for _, fn := range s.domainsChanged {
		fn()
	}
	return p, nil
}

// ListSections lists a page's sections in order.
func (s *Service) ListSections(ctx context.Context, orgID, pageID uuid.UUID) ([]Section, error) {
	if _, err := s.store.GetPage(ctx, orgID, pageID); err != nil {
		return nil, err
	}
	return s.store.ListSections(ctx, orgID, pageID)
}

// CreateSection adds a heading at the end of the page.
func (s *Service) CreateSection(ctx context.Context, orgID, pageID uuid.UUID, title string) (Section, error) {
	title, err := normalizeTitle(title)
	if err != nil {
		return Section{}, err
	}
	var out Section
	err = s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.store.LockPage(ctx, orgID, pageID); err != nil {
			return err
		}
		n, err := s.store.CountSections(ctx, orgID, pageID)
		if err != nil {
			return err
		}
		if n >= MaxSectionsPerPage {
			return invalid(fmt.Sprintf("a page has at most %d sections", MaxSectionsPerPage))
		}
		out, err = s.store.CreateSection(ctx, orgID, Section{ID: s.newID(), PageID: pageID, Title: title})
		return err
	})
	return out, err
}

// UpdateSection renames a heading.
func (s *Service) UpdateSection(ctx context.Context, orgID, pageID, id uuid.UUID, title string) (Section, error) {
	title, err := normalizeTitle(title)
	if err != nil {
		return Section{}, err
	}
	return s.store.UpdateSection(ctx, orgID, Section{ID: id, PageID: pageID, Title: title})
}

// DeleteSection deletes a heading; its components stay on the page,
// unsectioned (plan R6).
func (s *Service) DeleteSection(ctx context.Context, orgID, pageID, id uuid.UUID) (Section, error) {
	var gone Section
	err := s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.store.LockPage(ctx, orgID, pageID); err != nil {
			return err
		}
		list, err := s.store.ListSections(ctx, orgID, pageID)
		if err != nil {
			return err
		}
		found := false
		for _, sec := range list {
			if sec.ID == id {
				gone, found = sec, true
			}
		}
		if !found {
			return ErrNotFound
		}
		return s.store.DeleteSection(ctx, orgID, pageID, id)
	})
	return gone, err
}

// ReorderSections puts the page's sections in the order of ids, which
// must name every section of the page exactly once (plan R5).
func (s *Service) ReorderSections(ctx context.Context, orgID, pageID uuid.UUID, ids []uuid.UUID) ([]Section, error) {
	var out []Section
	err := s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.store.LockPage(ctx, orgID, pageID); err != nil {
			return err
		}
		list, err := s.store.ListSections(ctx, orgID, pageID)
		if err != nil {
			return err
		}
		current := make([]uuid.UUID, len(list))
		for i, sec := range list {
			current[i] = sec.ID
		}
		if !sameSet(current, ids) {
			return ErrConflict
		}
		for i, id := range ids {
			if err := s.store.SetSectionPosition(ctx, orgID, pageID, id, i); err != nil {
				return err
			}
		}
		out, err = s.store.ListSections(ctx, orgID, pageID)
		return err
	})
	return out, err
}

// sameSet reports whether want names exactly the ids of have, each once.
func sameSet(have, want []uuid.UUID) bool {
	if len(have) != len(want) {
		return false
	}
	seen := make(map[uuid.UUID]bool, len(have))
	for _, id := range have {
		seen[id] = true
	}
	for _, id := range want {
		if !seen[id] {
			return false
		}
		delete(seen, id)
	}
	return true
}
