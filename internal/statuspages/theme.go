package statuspages

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// The theme of a page (backlog 5.9; spec "5C-1"; plan
// docs/superpowers/plans/2026-12-01-status-pages-5C-1-theming.md): an
// accent colour with readable text on it, and per-language overrides of
// the public labels.

// MinContrast is the WCAG AA ratio for normal text.
const MinContrast = 4.5

// maxLabelLen bounds a label override (plan R8).
const maxLabelLen = 40

// TextColour is the text a page writes on its accent colour.
type TextColour string

const (
	TextBlack TextColour = "black"
	TextWhite TextColour = "white"
)

var accentPattern = regexp.MustCompile(`^#?[0-9a-fA-F]{6}$`)

// normalizeAccent checks an accent colour (plan R6): empty, or six hex
// digits with an optional leading #, answered as lower-case #rrggbb. A
// colour on which neither black nor white text reaches MinContrast is
// refused; no colour does, but the rule is the spec's.
func normalizeAccent(in string) (string, error) {
	in = strings.TrimSpace(in)
	if in == "" {
		return "", nil
	}
	if !accentPattern.MatchString(in) {
		return "", invalid("the accent colour must be six hex digits such as #1a7f5a")
	}
	c := "#" + strings.ToLower(strings.TrimPrefix(in, "#"))
	if textContrast(c) < MinContrast {
		return "", invalid("neither black nor white text is readable on this accent colour")
	}
	return c, nil
}

// luminance is the WCAG relative luminance of #rrggbb; a malformed colour
// reads as black.
func luminance(hex string) float64 {
	v, err := strconv.ParseUint(strings.TrimPrefix(hex, "#"), 16, 32)
	if err != nil || len(hex) != 7 {
		return 0
	}
	channel := func(c uint64) float64 {
		s := float64(c) / 255
		if s <= 0.04045 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*channel(v>>16&0xff) + 0.7152*channel(v>>8&0xff) + 0.0722*channel(v&0xff)
}

// Contrast is the WCAG contrast ratio of two #rrggbb colours, 1 to 21.
func Contrast(a, b string) float64 {
	la, lb := luminance(a), luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// TextOn is the text colour for an accent: black or white, whichever
// contrasts more (plan R6).
func TextOn(accent string) TextColour {
	if Contrast(accent, "#000000") > Contrast(accent, "#ffffff") {
		return TextBlack
	}
	return TextWhite
}

// textContrast is the contrast of TextOn's choice.
func textContrast(accent string) float64 {
	return max(Contrast(accent, "#000000"), Contrast(accent, "#ffffff"))
}

// LabelSet is one language's label overrides; an empty field keeps the
// default (plan R8).
type LabelSet struct {
	Operational string `json:"operational,omitempty"`
	Degraded    string `json:"degraded,omitempty"`
	Outage      string `json:"outage,omitempty"`
	Maintenance string `json:"maintenance,omitempty"`
	NoData      string `json:"no_data,omitempty"`
	// Banner replaces "All systems operational".
	Banner string `json:"banner,omitempty"`
}

// fields lists the set's texts with their names, for checks and counts.
func (s *LabelSet) fields() []struct {
	name string
	v    *string
} {
	return []struct {
		name string
		v    *string
	}{
		{"operational", &s.Operational}, {"degraded", &s.Degraded}, {"outage", &s.Outage},
		{"maintenance", &s.Maintenance}, {"no_data", &s.NoData}, {"banner", &s.Banner},
	}
}

// state answers the set's text for st, or "".
func (s LabelSet) state(st State) string {
	switch st {
	case StateOperational:
		return s.Operational
	case StateDegraded:
		return s.Degraded
	case StateOutage:
		return s.Outage
	case StateMaintenance:
		return s.Maintenance
	case StateNoData:
		return s.NoData
	}
	return ""
}

// Labels are a page's overrides by language.
type Labels struct {
	EN LabelSet
	DE LabelSet
}

// DefaultLabels are the public page's own words (spec "State of a
// component"); the editor shows them as placeholders.
var DefaultLabels = Labels{
	EN: LabelSet{
		Operational: "Operational", Degraded: "Degraded performance", Outage: "Outage",
		Maintenance: "Under maintenance", NoData: "No data", Banner: "All systems operational",
	},
	DE: LabelSet{
		Operational: "In Betrieb", Degraded: "Eingeschränkte Leistung", Outage: "Ausfall",
		Maintenance: "In Wartung", NoData: "Keine Daten", Banner: "Alle Systeme in Betrieb",
	},
}

// set answers the language's set; anything but "de" is English.
func (l Labels) set(lang string) LabelSet {
	if lang == "de" {
		return l.DE
	}
	return l.EN
}

// StateLabel is the public label of st in lang: the override, else the
// default.
func (l Labels) StateLabel(lang string, st State) string {
	if v := l.set(lang).state(st); v != "" {
		return v
	}
	return DefaultLabels.set(lang).state(st)
}

// BannerLabel is the banner's text for an overall state in lang: the
// banner override (or "All systems operational") when operational, the
// state's label otherwise.
func (l Labels) BannerLabel(lang string, st State) string {
	if st != StateOperational {
		return l.StateLabel(lang, st)
	}
	if v := l.set(lang).Banner; v != "" {
		return v
	}
	return DefaultLabels.set(lang).Banner
}

// Count is the number of overrides set.
func (l Labels) Count() int {
	n := 0
	for _, s := range []*LabelSet{&l.EN, &l.DE} {
		for _, f := range s.fields() {
			if *f.v != "" {
				n++
			}
		}
	}
	return n
}

// MarshalJSON writes {"en": {…}, "de": {…}} without empty sets.
func (l Labels) MarshalJSON() ([]byte, error) {
	out := map[string]LabelSet{}
	if l.EN != (LabelSet{}) {
		out["en"] = l.EN
	}
	if l.DE != (LabelSet{}) {
		out["de"] = l.DE
	}
	return json.Marshal(out)
}

// UnmarshalJSON reads what MarshalJSON writes.
func (l *Labels) UnmarshalJSON(raw []byte) error {
	var in map[string]LabelSet
	if err := json.Unmarshal(raw, &in); err != nil {
		return err
	}
	*l = Labels{EN: in["en"], DE: in["de"]}
	return nil
}

// normalizeLabels trims and checks every override (plan R8).
func normalizeLabels(in Labels) (Labels, error) {
	out := in
	for _, l := range []struct {
		lang string
		s    *LabelSet
	}{{"en", &out.EN}, {"de", &out.DE}} {
		for _, f := range l.s.fields() {
			*f.v = strings.TrimSpace(*f.v)
			if msg := checkText(l.lang+" label "+f.name, *f.v, false, maxLabelLen); msg != "" {
				return Labels{}, invalid(msg)
			}
		}
	}
	return out, nil
}
