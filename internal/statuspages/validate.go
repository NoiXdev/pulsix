package statuspages

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Bounds of the texts a person types (plan R3).
const (
	maxNameLen             = 100
	maxPageDescLen         = 500
	maxComponentDescLen    = 200
	maxCheckKeyLen         = 100
	maxItemLen             = 500
	defaultLanguage        = "en"
	defaultTimezone        = "UTC"
	slugMinLen, slugMaxLen = 3, 40
)

// slugPattern is plan R2: a lower-case DNS label of 3 to 40 characters
// that starts with a letter and does not end with a hyphen. The table's
// CHECK holds the same expression.
var slugPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,38}[a-z0-9]$`)

// reservedSlugs would read as the installation's own names in the
// host-name form (<slug>.<status domain>).
var reservedSlugs = []string{"www", "api", "status", "admin", "app", "mail"}

// ValidateSlug reports whether slug may name a page (plan R2).
func ValidateSlug(slug string) error {
	if !slugPattern.MatchString(slug) {
		return fmt.Errorf("%w: the address must be %d to %d lower-case letters, digits and hyphens, start with a letter and not end with a hyphen",
			ErrInvalidInput, slugMinLen, slugMaxLen)
	}
	// Hyphens at positions 3 and 4 are the reserved form of a DNS label
	// (RFC 5891, "xn--" for IDNA A-labels): in the host-name address a
	// browser may show such a label as Unicode, a homograph of another
	// customer's name on a shared status domain (fix round 1, finding 3).
	if len(slug) >= 4 && slug[2:4] == "--" {
		return fmt.Errorf("%w: the address must not have two hyphens as its third and fourth characters", ErrInvalidInput)
	}
	if slices.Contains(reservedSlugs, slug) {
		return fmt.Errorf("%w: the address %q is reserved", ErrInvalidInput, slug)
	}
	return nil
}

// checkText is plan R3's rule for one field, already trimmed: required
// when need, at most limit characters, no control characters, and no
// invisible formatting or direction characters (Unicode Cf and Co, which
// could make a public page read differently from what the admin GUI
// shows). It returns the refusal, or "".
func checkText(field, v string, need bool, limit int) string {
	if v == "" {
		if need {
			return field + " is required"
		}
		return ""
	}
	if utf8.RuneCountInString(v) > limit {
		return fmt.Sprintf("%s must be at most %d characters", field, limit)
	}
	if strings.IndexFunc(v, unicode.IsControl) >= 0 {
		return field + " must not contain control characters"
	}
	if strings.IndexFunc(v, func(r rune) bool { return unicode.In(r, unicode.Cf, unicode.Co) }) >= 0 {
		return field + " must not contain invisible formatting or direction characters"
	}
	return ""
}

// checkMultiline is checkText for a description, where line breaks are
// allowed.
func checkMultiline(field, v string, limit int) string {
	return checkText(field, strings.NewReplacer("\r\n", " ", "\n", " ").Replace(v), false, limit)
}

func invalid(msg string) error { return fmt.Errorf("%w: %s", ErrInvalidInput, msg) }

// normalizePage trims and checks a page's fields and fills the defaults.
func normalizePage(in PageInput) (Page, error) {
	p := Page{
		Slug: strings.TrimSpace(in.Slug), Name: strings.TrimSpace(in.Name),
		Description: strings.TrimSpace(strings.ReplaceAll(in.Description, "\r\n", "\n")),
		Language:    strings.TrimSpace(in.Language), Timezone: strings.TrimSpace(in.Timezone), Published: in.Published,
	}
	if err := ValidateSlug(p.Slug); err != nil {
		return Page{}, err
	}
	if msg := checkText("name", p.Name, true, maxNameLen); msg != "" {
		return Page{}, invalid(msg)
	}
	if msg := checkMultiline("description", p.Description, maxPageDescLen); msg != "" {
		return Page{}, invalid(msg)
	}
	if p.Language == "" {
		p.Language = defaultLanguage
	}
	if p.Language != "en" && p.Language != "de" {
		return Page{}, invalid("language must be en or de")
	}
	if p.Timezone == "" {
		p.Timezone = defaultTimezone
	}
	// "Local" is the manager's own zone, not a name a page can carry.
	if _, err := time.LoadLocation(p.Timezone); err != nil || p.Timezone == "Local" {
		return Page{}, invalid("time zone must be an IANA name such as Europe/Berlin")
	}
	return p, nil
}

// normalizeTitle checks a section title.
func normalizeTitle(title string) (string, error) {
	title = strings.TrimSpace(title)
	if msg := checkText("title", title, true, maxNameLen); msg != "" {
		return "", invalid(msg)
	}
	return title, nil
}

// normalizeComponent trims and checks a component's fields and clears the
// target fields its kind does not use, so the stored row has exactly the
// shape the table's CHECK allows.
func normalizeComponent(in ComponentInput) (ComponentInput, error) {
	out := ComponentInput{
		SectionID: in.SectionID, DisplayName: strings.TrimSpace(in.DisplayName),
		Description: strings.TrimSpace(in.Description),
	}
	if msg := checkText("display name", out.DisplayName, true, maxNameLen); msg != "" {
		return ComponentInput{}, invalid(msg)
	}
	if msg := checkText("description", out.Description, false, maxComponentDescLen); msg != "" {
		return ComponentInput{}, invalid(msg)
	}
	t := in.Target
	switch t.Kind {
	case TargetHost:
		if t.HostID == uuid.Nil {
			return ComponentInput{}, invalid("a host component needs a host")
		}
		out.Target = Target{Kind: TargetHost, HostID: t.HostID}
	case TargetGroup:
		if t.GroupID == uuid.Nil {
			return ComponentInput{}, invalid("a group component needs a monitoring group")
		}
		out.Target = Target{Kind: TargetGroup, GroupID: t.GroupID}
	case TargetCheck:
		key, item := strings.TrimSpace(t.CheckKey), t.Item
		if t.HostID == uuid.Nil {
			return ComponentInput{}, invalid("a check component needs a host")
		}
		if msg := checkText("check key", key, true, maxCheckKeyLen); msg != "" {
			return ComponentInput{}, invalid(msg)
		}
		if msg := checkText("item", item, false, maxItemLen); msg != "" {
			return ComponentInput{}, invalid(msg)
		}
		out.Target = Target{Kind: TargetCheck, HostID: t.HostID, CheckKey: key, Item: item}
	default:
		return ComponentInput{}, invalid("target kind must be host, group or check")
	}
	return out, nil
}
