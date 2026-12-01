package maintenance

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/cronexpr"
)

const (
	maxTitleRunes = 100
	maxTextRunes  = 2000
	// maxPages is statuspages.MaxPagesPerOrg: a window can be on every page.
	maxPages     = 50
	maxNameRunes = 100
	maxNoteRunes = 1000
	minDuration  = time.Minute
	maxDuration  = 31 * 24 * time.Hour
	maxOneOff    = 366 * 24 * time.Hour
)

// normalize validates an input into the window's fields; id, org and the
// bookkeeping fields are the caller's.
func normalize(in Input, now time.Time) (Window, error) {
	var w Window
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > maxNameRunes {
		return w, fmt.Errorf("%w: name must be 1-%d characters", ErrInvalidInput, maxNameRunes)
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return w, fmt.Errorf("%w: name must not contain control characters", ErrInvalidInput)
		}
	}
	w.Name = name
	if utf8.RuneCountInString(in.Note) > maxNoteRunes {
		return w, fmt.Errorf("%w: note must be at most %d characters", ErrInvalidInput, maxNoteRunes)
	}
	w.Note = in.Note
	switch in.TargetKind {
	case TargetHost, TargetGroup, TargetMonitoringGroup, TargetCluster:
		if in.TargetID == nil {
			return w, fmt.Errorf("%w: a %s window needs target_id", ErrInvalidInput, in.TargetKind)
		}
	case TargetOrg:
		if in.TargetID != nil {
			return w, fmt.Errorf("%w: an organization window takes no target_id", ErrInvalidInput)
		}
	default:
		return w, fmt.Errorf("%w: target_kind must be host, inventory_group, monitoring_group, cluster or org", ErrInvalidInput)
	}
	w.TargetKind, w.TargetID = in.TargetKind, in.TargetID

	// Through reasonOrDefault (store_sql.go), not a second copy of the
	// same `if r == "" ` here (backlog 4.21): the store applies that
	// default to a Window built directly, and two statements of one rule
	// are free to drift — the one that moved would then decide which
	// path a caller happened to take.
	reason := reasonOrDefault(in.Reason)
	switch reason {
	case ReasonMaintenance, ReasonSilence:
	default:
		return w, fmt.Errorf("%w: reason must be maintenance or silence", ErrInvalidInput)
	}
	w.Reason = reason
	if err := normalizeVisibility(&w, in); err != nil {
		return w, err
	}

	cron := strings.TrimSpace(in.Cron)
	if cron == "" {
		if in.Duration != "" || in.Timezone != "" {
			return w, fmt.Errorf("%w: duration and timezone belong to a recurring window (cron)", ErrInvalidInput)
		}
		if in.StartsAt == nil || in.EndsAt == nil {
			return w, fmt.Errorf("%w: a one-off window needs starts_at and ends_at; a recurring one needs cron", ErrInvalidInput)
		}
		if !in.EndsAt.After(*in.StartsAt) || in.EndsAt.Sub(*in.StartsAt) > maxOneOff {
			return w, fmt.Errorf("%w: ends_at must be after starts_at, at most 366 days later", ErrInvalidInput)
		}
		start, end := in.StartsAt.UTC(), in.EndsAt.UTC()
		w.StartsAt, w.EndsAt = &start, &end
		return w, nil
	}
	if in.StartsAt != nil || in.EndsAt != nil {
		return w, fmt.Errorf("%w: a recurring window has no starts_at or ends_at", ErrInvalidInput)
	}
	expr, err := cronexpr.Parse(cron)
	if err != nil {
		return w, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	d, err := time.ParseDuration(in.Duration)
	if err != nil || d < minDuration || d > maxDuration {
		return w, fmt.Errorf("%w: duration must be between 1m and 744h (31 days)", ErrInvalidInput)
	}
	if d%time.Minute != 0 {
		return w, fmt.Errorf("%w: duration must be whole minutes", ErrInvalidInput)
	}
	if in.Timezone == "" || in.Timezone == "Local" {
		return w, fmt.Errorf("%w: timezone must be an IANA name such as Europe/Berlin or UTC", ErrInvalidInput)
	}
	loc, err := time.LoadLocation(in.Timezone)
	if err != nil {
		return w, fmt.Errorf("%w: unknown timezone %q", ErrInvalidInput, in.Timezone)
	}
	if expr.Next(now, loc).IsZero() {
		return w, fmt.Errorf("%w: the expression never fires", ErrInvalidInput)
	}
	w.Cron, w.Duration, w.Timezone = expr.String(), d, in.Timezone
	return w, nil
}

// normalizeVisibility validates the public announcement (plan 5A-3 R1,
// R3). An empty visibility is internal here; Service.Update replaces it
// with the stored one (R4). The title and text reach a public page, so
// they refuse control and format characters (5A-1 R3); the text keeps
// its line breaks and tabs.
func normalizeVisibility(w *Window, in Input) error {
	switch in.Visibility {
	case "", VisibilityInternal:
		if in.PublicTitle != "" || in.PublicText != "" || len(in.PageIDs) > 0 {
			return fmt.Errorf("%w: public_title, public_text and page_ids belong to a public window", ErrInvalidInput)
		}
		w.Visibility = VisibilityInternal
		return nil
	case VisibilityPublic:
	default:
		return fmt.Errorf("%w: visibility must be internal or public", ErrInvalidInput)
	}
	if w.Reason != ReasonMaintenance {
		return fmt.Errorf("%w: only a maintenance window can be public; a silence is never announced", ErrInvalidInput)
	}
	title := strings.TrimSpace(in.PublicTitle)
	if title == "" || utf8.RuneCountInString(title) > maxTitleRunes {
		return fmt.Errorf("%w: a public window needs a public title of 1-%d characters", ErrInvalidInput, maxTitleRunes)
	}
	if !printable(title, false) {
		return fmt.Errorf("%w: the public title must not contain control characters", ErrInvalidInput)
	}
	text := strings.TrimSpace(strings.ReplaceAll(in.PublicText, "\r\n", "\n"))
	if utf8.RuneCountInString(text) > maxTextRunes {
		return fmt.Errorf("%w: the public text must be at most %d characters", ErrInvalidInput, maxTextRunes)
	}
	if !printable(text, true) {
		return fmt.Errorf("%w: the public text must not contain control characters other than line breaks and tabs", ErrInvalidInput)
	}
	seen := map[uuid.UUID]bool{}
	var pages []PageRef
	for _, id := range in.PageIDs {
		if id == uuid.Nil {
			return fmt.Errorf("%w: a page id is empty", ErrInvalidInput)
		}
		if !seen[id] {
			seen[id] = true
			pages = append(pages, PageRef{ID: id})
		}
	}
	if len(pages) == 0 || len(pages) > maxPages {
		return fmt.Errorf("%w: a public window is announced on 1-%d status pages", ErrInvalidInput, maxPages)
	}
	w.Visibility, w.PublicTitle, w.PublicText, w.Pages = VisibilityPublic, title, text, pages
	return nil
}

// printable reports whether s holds no control, format or private-use
// character; multiline also lets line feeds and tabs through.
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
