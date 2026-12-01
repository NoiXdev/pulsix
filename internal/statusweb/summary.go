package statusweb

import (
	"encoding/json"
	"time"

	"github.com/noixdev/pulsix/internal/statuspages"
)

// summary is the page's JSON feed (plan 5C-1 R10): what the page shows,
// in fixed words a program can read. Like the page it carries no
// identifier and nothing internal; labels never apply.
type summary struct {
	Name        string               `json:"name"`
	State       statuspages.State    `json:"state"`
	Components  []summaryComponent   `json:"components"`
	Incidents   []summaryIncident    `json:"incidents"`
	Maintenance []summaryMaintenance `json:"maintenance"`
}

type summaryComponent struct {
	Name  string            `json:"name"`
	State statuspages.State `json:"state"`
}

type summaryIncident struct {
	Title     string                     `json:"title"`
	Status    string                     `json:"status"`
	Impact    statuspages.IncidentImpact `json:"impact"`
	UpdatedAt *time.Time                 `json:"updated_at,omitempty"`
}

type summaryMaintenance struct {
	Title string    `json:"title"`
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// summaryJSON encodes p's feed: components in page order, the open
// incidents the page lists with their newest update's time, and the
// announced maintenance, times in the page's time zone.
func summaryJSON(p statuspages.PublicPage) (string, error) {
	s := summary{
		Name: p.Name, State: p.Overall,
		Components: []summaryComponent{}, Incidents: []summaryIncident{}, Maintenance: []summaryMaintenance{},
	}
	for _, sec := range p.Sections {
		for _, c := range sec.Components {
			s.Components = append(s.Components, summaryComponent{Name: c.Name, State: c.State})
		}
	}
	for _, inc := range p.Incidents {
		si := summaryIncident{Title: inc.Title, Status: inc.Status, Impact: inc.Impact}
		if len(inc.Updates) > 0 {
			at := inc.Updates[0].At
			si.UpdatedAt = &at
		}
		s.Incidents = append(s.Incidents, si)
	}
	for _, m := range p.Maintenance {
		s.Maintenance = append(s.Maintenance, summaryMaintenance{Title: m.Title, Start: m.Start, End: m.End})
	}
	raw, err := json.Marshal(s)
	return string(raw), err
}
