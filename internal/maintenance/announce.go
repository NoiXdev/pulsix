package maintenance

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Announcement limits (plan 5A-3 R8).
const (
	// AnnounceAhead is how far ahead a status page announces maintenance.
	AnnounceAhead = 14 * 24 * time.Hour
	// MaxAnnouncements bounds one page's list.
	MaxAnnouncements = 20
)

// Announcements lists what the status page pageID announces at the
// service's now: each public window linked to it with its first stretch
// overlapping [now, now + AnnounceAhead) — the active stretch if one is
// running, else the next, through the calendar's own expansion
// (Occurrences). Ended windows have no such stretch and drop out. Ordered
// by start, then title; at most MaxAnnouncements. A window that no longer
// evaluates is left out and logged, like the calendar does: the page is
// not a safety guard. Call it scoped to the organization.
func (s *Service) Announcements(ctx context.Context, orgID, pageID uuid.UUID) ([]Announcement, error) {
	now := s.now()
	windows, err := s.store.PublicWindowsForPage(ctx, orgID, pageID, now)
	if err != nil {
		return nil, err
	}
	var out []Announcement
	for _, w := range windows {
		occ, _, err := Occurrences(w, now, now.Add(AnnounceAhead), 1)
		if err != nil {
			s.log.ErrorContext(ctx, "maintenance window does not evaluate; leaving it off the status page", "window", w.ID, "org", orgID, "err", err)
			continue
		}
		if len(occ) == 0 {
			continue
		}
		o := occ[0]
		out = append(out, Announcement{WindowID: w.ID, Timetable: timetable(w), Recurring: w.Recurring(), LinkedAt: w.LinkedAt, Title: w.PublicTitle, Text: w.PublicText, Start: o.Start, End: o.End, Active: !o.Start.After(now)})
	}
	slices.SortFunc(out, func(a, b Announcement) int {
		if c := a.Start.Compare(b.Start); c != 0 {
			return c
		}
		return strings.Compare(a.Title, b.Title)
	})
	if len(out) > MaxAnnouncements {
		out = out[:MaxAnnouncements]
	}
	return out, nil
}

// timetable is what decides a window's stretches, as one string.
func timetable(w Window) string {
	if w.Recurring() {
		return "every|" + w.Cron + "|" + w.Duration.String() + "|" + w.Timezone
	}
	var start, end string
	if w.StartsAt != nil {
		start = w.StartsAt.UTC().Format(time.RFC3339)
	}
	if w.EndsAt != nil {
		end = w.EndsAt.UTC().Format(time.RFC3339)
	}
	return "once|" + start + "|" + end
}
