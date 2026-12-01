package statuspages

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
)

// PublicPage is everything a public status page shows (plan 5A-2 R5). It
// carries no identifier and nothing about a target: only the names and
// descriptions the organization typed for the public, the states, and
// the history. The renderer cannot leak what it never receives.
type PublicPage struct {
	Name, Description string
	// Language is the page's default language, "en" or "de".
	Language string
	Overall  State
	// Sections come in page order; the first has no title when the page
	// has components outside every section. Sections without components
	// are left out.
	Sections []PublicSection
	// Maintenance is the announced maintenance, active or ahead, in
	// order (plan 5A-3 R9).
	Maintenance []PublicMaintenance
	// Incidents are the open incidents, newest first; PastIncidents those
	// resolved within 14 days, last resolved first (plan 5B
	// R9, R12).
	Incidents, PastIncidents []PublicIncident
	// The theme (plan 5C-1): AccentColor is "" or #rrggbb, LogoHash the
	// logo's SHA-256 (a hash of public bytes, used as a cache key in the
	// logo's URL) or "", Labels the overrides, Indexable the robots
	// switch.
	AccentColor string
	LogoHash    string
	Labels      Labels
	Indexable   bool
	// Subscribe offers the subscription form, with PrivacyURL beneath it
	// when set (plan 5C-3 R8): the page's switch is on and the
	// installation can send mail.
	Subscribe  bool
	PrivacyURL string
}

// PublicMaintenance is one announced stretch of public maintenance: the
// title and text written for the public, and its start and end in the
// page's time zone. Nothing else of the window comes this way.
type PublicMaintenance struct {
	Title, Text string
	Start, End  time.Time
	// Active is true while the stretch is running.
	Active bool
}

// Announcements lists the maintenance a page announces (plan 5A-3 R8);
// internal/app adapts the maintenance windows to it. Called scoped to the
// page's organization.
type Announcements interface {
	Announcements(ctx context.Context, orgID, pageID uuid.UUID) ([]PublicMaintenance, error)
}

// PublicSection is a heading with its components.
type PublicSection struct {
	Title      string
	Components []PublicComponent
}

// PublicComponent is one row of a public page.
type PublicComponent struct {
	Name, Description string
	State             State
	// Days are the HistoryDays bars, oldest first.
	Days []Day
	// Uptime is the percentage over the shown days; UptimeKnown is false
	// when nothing was observed.
	Uptime      float64
	UptimeKnown bool
	// Incident is set while an open incident on the page affects the
	// component (plan 5B R10).
	Incident bool
}

// PublicPage reads the published page with slug as a visitor sees it at
// the service's now. An unknown slug, a malformed one and an unpublished
// page are all ErrNotFound (plan 5A-2 R6). The page is found across
// organizations; everything after runs scoped to its organization.
func (s *Service) PublicPage(ctx context.Context, slug string) (PublicPage, error) {
	if ValidateSlug(slug) != nil {
		return PublicPage{}, ErrNotFound
	}
	p, err := s.store.PublishedPage(ctx, slug)
	if err != nil {
		return PublicPage{}, err
	}
	return s.publicFrom(ctx, p)
}

// PublicPageByDomain reads the published page pageID when it serves the
// verified custom domain (plan 5C-2 R9): the claim and the page are
// joined in the database, so a domain only ever names its own page, and
// a caller whose index still names a page the domain moved away from
// finds nothing (fix round 1, I1). Everything else is ErrNotFound.
func (s *Service) PublicPageByDomain(ctx context.Context, domain string, pageID uuid.UUID) (PublicPage, error) {
	p, err := s.store.PublishedPageByDomain(ctx, domain, pageID)
	if err != nil {
		return PublicPage{}, err
	}
	return s.publicFrom(ctx, p)
}

// PublicLogoByDomain reads the logo of the published page pageID when it
// serves the verified custom domain; ErrNotFound otherwise.
func (s *Service) PublicLogoByDomain(ctx context.Context, domain string, pageID uuid.UUID) ([]byte, error) {
	return s.store.PublishedLogoByDomain(ctx, domain, pageID)
}

// PublicDomains answers every custom domain whose control was proven
// (verified now, or verified before and given up less than
// DomainLapseRouting ago), with the page serving it or uuid.Nil while
// none does (plan 5C-2 R10; fix round 1, C1; fix round 2, N1), for the
// public listener's routing. A claim never verified, or given up longer
// ago, is not in it: it routes nothing.
func (s *Service) PublicDomains(ctx context.Context) (map[string]uuid.UUID, error) {
	return s.store.DomainClaims(ctx, s.now().Add(-DomainLapseRouting))
}

// publicFrom builds the public read model of the published page p; every
// read after the lookup runs scoped to p's organization.
func (s *Service) publicFrom(ctx context.Context, p Page) (PublicPage, error) {
	ctx = db.WithOrgScope(ctx, p.OrgID)
	sections, err := s.store.ListSections(ctx, p.OrgID, p.ID)
	if err != nil {
		return PublicPage{}, err
	}
	cs, err := s.store.ListComponents(ctx, p.OrgID, p.ID)
	if err != nil {
		return PublicPage{}, err
	}
	now := s.now()
	states, err := s.eval.States(ctx, p.OrgID, cs, now)
	if err != nil {
		return PublicPage{}, err
	}
	loc := location(p.Timezone)
	ids := make([]uuid.UUID, len(cs))
	for i, c := range cs {
		ids[i] = c.ID
	}
	days, err := s.store.ComponentDays(ctx, p.OrgID, ids, historyStart(now, loc))
	if err != nil {
		return PublicPage{}, fmt.Errorf("read component history: %w", err)
	}
	out := PublicPage{
		Name: p.Name, Description: p.Description, Language: p.Language,
		AccentColor: p.AccentColor, LogoHash: p.LogoHash, Labels: p.Labels, Indexable: p.Indexable,
	}
	if p.SubscriptionsEnabled && s.canMail != nil && s.canMail(ctx) {
		out.Subscribe, out.PrivacyURL = true, p.PrivacyURL
	}
	rows := make([]PublicComponent, len(cs))
	byID := make(map[uuid.UUID]*PublicComponent, len(cs))
	var all []State
	for i, c := range cs {
		st := states[c.ID]
		all = append(all, st)
		pct, known := uptime(days[c.ID])
		rows[i] = PublicComponent{
			Name: c.DisplayName, Description: c.Description, State: st,
			Days: buildDays(days[c.ID], now, loc, c.CreatedAt), Uptime: pct, UptimeKnown: known,
		}
		byID[c.ID] = &rows[i]
	}
	out.Overall = Overall(all)
	if s.incidents != nil {
		list, err := s.incidents.PageIncidents(ctx, p.OrgID, p.ID, historyStart(now, loc))
		if err != nil {
			return PublicPage{}, fmt.Errorf("read incidents: %w", err)
		}
		applyIncidents(&out, list, cs, byID, now, loc)
	}
	bySection := map[uuid.UUID][]PublicComponent{}
	var unsectioned []PublicComponent
	for i, c := range cs {
		if c.SectionID == nil {
			unsectioned = append(unsectioned, rows[i])
			continue
		}
		bySection[*c.SectionID] = append(bySection[*c.SectionID], rows[i])
	}
	if s.announce != nil {
		list, err := s.announce.Announcements(ctx, p.OrgID, p.ID)
		if err != nil {
			return PublicPage{}, fmt.Errorf("read announced maintenance: %w", err)
		}
		for _, m := range list {
			m.Start, m.End = m.Start.In(loc), m.End.In(loc)
			out.Maintenance = append(out.Maintenance, m)
		}
	}
	if len(unsectioned) > 0 {
		out.Sections = append(out.Sections, PublicSection{Components: unsectioned})
	}
	for _, sec := range sections {
		if comps := bySection[sec.ID]; len(comps) > 0 {
			out.Sections = append(out.Sections, PublicSection{Title: sec.Title, Components: comps})
		}
	}
	return out, nil
}

// location loads a page's time zone; one that no longer loads (the
// system's zone data changed) falls back to UTC rather than hiding the
// page.
func location(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil || name == "" {
		return time.UTC
	}
	return loc
}
