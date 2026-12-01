package statusweb

import (
	"fmt"
	"html/template"
	"strings"

	"github.com/noixdev/pulsix/internal/safemd"
	"github.com/noixdev/pulsix/internal/statuspages"
)

// view is what the templates read.
type view struct {
	T       texts
	Title   string
	Heading string
	Body    string
	Page    statuspages.PublicPage
	Banner  string
	// The theme (plan 5C-1): Theme is the stylesheet the accent adds,
	// Band whether the header is a band, LogoURL the logo's address,
	// Indexable whether the robots meta tag is left out.
	Theme       template.CSS
	Band        bool
	LogoURL     string
	Indexable   bool
	Sections    []sectionView
	Maintenance []maintenanceView
	// Incidents and PastIncidents (plan 5B R12).
	Incidents, PastIncidents []incidentView
	// FormAction is where the subscription form posts; Button and Back
	// are a notice's button label and link back to the page (plan 5C-3).
	FormAction   string
	Button, Back string
}

// incidentView is one incident (plan 5B R12).
type incidentView struct {
	Title       string
	Impact      statuspages.IncidentImpact
	ImpactLabel string
	StatusLabel string
	Affected    string
	Resolved    string
	Updates     []updateView
	// Earlier says how many older updates the page leaves out (ruling
	// R29), or is empty.
	Earlier string
}

// updateView is one update; Body is safemd's output, the one place the
// page writes HTML it did not escape itself (plan 5B R14).
type updateView struct {
	StatusLabel string
	When        string
	Body        template.HTML
}

// maintenanceView is one announced stretch (plan 5A-3 R10).
type maintenanceView struct {
	Title, Text string
	Active      bool
	Badge       string
	Span        string
}

type sectionView struct {
	Title      string
	Components []componentView
}

type componentView struct {
	Name, Description string
	State             statuspages.State
	StateLabel        string
	HistoryLabel      string
	UptimeText        string
	Bars              []barView
	// Incident marks a component an open incident affects (plan 5B R10).
	Incident bool
}

type barView struct {
	Colour statuspages.DayColour
	Title  string
}

// pageView lays the page out for the template in language t, with the
// logo at logoURL ("" without one) and the subscription form posting to
// formAction.
func pageView(t texts, p statuspages.PublicPage, logoURL, formAction string) view {
	v := view{
		T: t, Title: p.Name, Page: p, Banner: p.Labels.BannerLabel(t.Lang, p.Overall),
		LogoURL: logoURL, Indexable: p.Indexable, FormAction: formAction,
	}
	v.Theme, v.Band = themeCSS(p.AccentColor)
	for _, s := range p.Sections {
		sv := sectionView{Title: s.Title}
		for _, c := range s.Components {
			// With nothing observed the page shows "—" (the spec; fix
			// round 1, finding 6), and the summary label says it in words.
			uptime, spoken := t.UptimeUnknown, t.UptimeUnread
			if c.UptimeKnown {
				uptime = fmt.Sprintf(t.Uptime, t.percent(c.Uptime))
				spoken = uptime
			}
			cv := componentView{
				Name: c.Name, Description: c.Description, State: c.State, StateLabel: p.Labels.StateLabel(t.Lang, c.State),
				UptimeText: uptime, HistoryLabel: fmt.Sprintf(t.HistoryLabel, c.Name, spoken), Incident: c.Incident,
			}
			for _, d := range c.Days {
				cv.Bars = append(cv.Bars, barView{Colour: d.Colour, Title: t.tooltip(d)})
			}
			sv.Components = append(sv.Components, cv)
		}
		v.Sections = append(v.Sections, sv)
	}
	for _, m := range p.Maintenance {
		badge := t.Scheduled
		if m.Active {
			badge = t.InProgress
		}
		v.Maintenance = append(v.Maintenance, maintenanceView{Title: m.Title, Text: m.Text, Active: m.Active, Badge: badge, Span: t.span(m.Start, m.End)})
	}
	for _, inc := range p.Incidents {
		v.Incidents = append(v.Incidents, t.incident(inc, p.Labels))
	}
	for _, inc := range p.PastIncidents {
		v.PastIncidents = append(v.PastIncidents, t.incident(inc, p.Labels))
	}
	return v
}

// impactState is the state whose label names an impact.
var impactState = map[statuspages.IncidentImpact]statuspages.State{
	statuspages.ImpactDegraded: statuspages.StateDegraded, statuspages.ImpactOutage: statuspages.StateOutage,
}

// incident lays one incident out in language t.
// The impact reads with the page's word for that state, so badge, banner
// and incident agree (5C-1 fix round 1, finding 6).
func (t texts) incident(inc statuspages.PublicIncident, labels statuspages.Labels) incidentView {
	iv := incidentView{
		Title: inc.Title, Impact: inc.Impact, ImpactLabel: labels.StateLabel(t.Lang, impactState[inc.Impact]), StatusLabel: t.IncidentStatus[inc.Status],
	}
	if len(inc.Components) > 0 {
		iv.Affected = fmt.Sprintf(t.Affected, strings.Join(inc.Components, ", "))
	}
	if !inc.ResolvedAt.IsZero() {
		iv.Resolved = fmt.Sprintf(t.ResolvedAt, t.moment(inc.ResolvedAt))
	}
	switch n := inc.EarlierUpdates; {
	case n == 1:
		iv.Earlier = t.EarlierOne
	case n > 1:
		iv.Earlier = fmt.Sprintf(t.EarlierMany, n)
	}
	for _, u := range inc.Updates {
		//nolint:gosec // safemd.Render escapes everything outside its fuzzed allow-list (plan 5B R14).
		iv.Updates = append(iv.Updates, updateView{StatusLabel: t.IncidentStatus[u.Status], When: t.moment(u.At), Body: template.HTML(safemd.Render(u.Body))})
	}
	return iv
}
