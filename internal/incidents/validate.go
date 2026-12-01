package incidents

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalidInput}, args...)...)
}

// printable reports whether s holds no control, format or private-use
// character; multiline also lets line feeds and tabs through (5A-1 R3,
// 5A-3 R3: these texts reach a public page).
func printable(s string, multiline bool) bool {
	for _, r := range s {
		if multiline && (r == '\n' || r == '\t') {
			continue
		}
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Co) {
			return false
		}
	}
	return true
}

func normalizeTitle(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || utf8.RuneCountInString(s) > MaxTitleLen {
		return "", invalid("the title must be 1 to %d characters", MaxTitleLen)
	}
	if !printable(s, false) {
		return "", invalid("the title must not contain line breaks, control or invisible formatting characters")
	}
	return s, nil
}

// normalizeBody folds CRLF to LF and trims; line breaks and tabs stay.
func normalizeBody(s string) (string, error) {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	if s == "" || utf8.RuneCountInString(s) > MaxBodyLen {
		return "", invalid("an update must be 1 to %d characters", MaxBodyLen)
	}
	if !printable(s, true) {
		return "", invalid("an update must not contain control or invisible formatting characters other than line breaks and tabs")
	}
	return s, nil
}

func normalizeStatus(s Status) error {
	switch s {
	case StatusInvestigating, StatusIdentified, StatusMonitoring, StatusResolved:
		return nil
	}
	return invalid("the status must be investigating, identified, monitoring or resolved")
}

func normalizeImpact(i Impact) error {
	if i == ImpactDegraded || i == ImpactOutage {
		return nil
	}
	return invalid("the impact must be degraded or outage")
}

// uniqueIDs drops duplicates, keeping the first occurrence's order, and
// holds the count to [least, most].
func uniqueIDs(in []uuid.UUID, field string, least, most int) ([]uuid.UUID, error) {
	seen := make(map[uuid.UUID]bool, len(in))
	var out []uuid.UUID
	for _, id := range in {
		if id == uuid.Nil {
			return nil, invalid("a %s id is empty", field)
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	if len(out) < least || len(out) > most {
		return nil, invalid("an incident has %d to %d %ss", least, most, field)
	}
	return out, nil
}

func normalizeSettings(in Settings) (Settings, error) {
	var err error
	out := Settings{Impact: in.Impact}
	if out.Title, err = normalizeTitle(in.Title); err != nil {
		return Settings{}, err
	}
	if err := normalizeImpact(in.Impact); err != nil {
		return Settings{}, err
	}
	if out.PageIDs, err = uniqueIDs(in.PageIDs, "status page", 1, MaxPages); err != nil {
		return Settings{}, err
	}
	if out.ComponentIDs, err = uniqueIDs(in.ComponentIDs, "component", 0, MaxComponents); err != nil {
		return Settings{}, err
	}
	return out, nil
}

func normalizeInput(in Input) (Input, error) {
	s, err := normalizeSettings(Settings{Title: in.Title, Impact: in.Impact, PageIDs: in.PageIDs, ComponentIDs: in.ComponentIDs})
	if err != nil {
		return Input{}, err
	}
	if err := normalizeStatus(in.Status); err != nil {
		return Input{}, err
	}
	body, err := normalizeBody(in.Body)
	if err != nil {
		return Input{}, err
	}
	if in.AlertID != nil && *in.AlertID == uuid.Nil {
		return Input{}, invalid("the alert id is empty")
	}
	return Input{Title: s.Title, Impact: s.Impact, Status: in.Status, Body: body, PageIDs: s.PageIDs, ComponentIDs: s.ComponentIDs, AlertID: in.AlertID}, nil
}

func normalizeFilter(f Filter) error {
	if f.Status == "" || f.Status == "open" {
		return nil
	}
	return normalizeStatus(Status(f.Status))
}
