package maintenance_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/maintenance"
)

// pageStore answers PublicWindowsForPage from a fixed list per page; the
// rest of the store is fakeStore's.
type pageStore struct {
	*fakeStore
	byPage map[uuid.UUID][]maintenance.Window
	err    error
}

func (p *pageStore) PublicWindowsForPage(_ context.Context, _, page uuid.UUID, _ time.Time) ([]maintenance.Window, error) {
	return p.byPage[page], p.err
}

// TestAnnouncements (plan 5A-3 R8): a page lists its public windows that
// are active or start within 14 days, a recurring one by its current or
// next stretch, ordered by start; ended and far-off ones are left out,
// and so is a window that does not evaluate.
func TestAnnouncements(t *testing.T) {
	now := at("2026-12-01T10:00:00Z")
	page, other := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	win := func(title string, start, end time.Time) maintenance.Window {
		return maintenance.Window{ID: uuid.Must(uuid.NewV7()), PublicTitle: title, PublicText: title + " text", StartsAt: ptr(start), EndsAt: ptr(end), Visibility: maintenance.VisibilityPublic}
	}
	recurring := maintenance.Window{
		ID: uuid.Must(uuid.NewV7()), PublicTitle: "Weekly", Visibility: maintenance.VisibilityPublic,
		Cron: "0 2 * * 6", Duration: 2 * time.Hour, Timezone: "Europe/Berlin", // Saturdays 02:00 Berlin
	}
	activeRecurring := maintenance.Window{
		ID: uuid.Must(uuid.NewV7()), PublicTitle: "Daily", Visibility: maintenance.VisibilityPublic,
		Cron: "30 9 * * *", Duration: time.Hour, Timezone: "UTC", // 09:30-10:30 UTC, active now
	}
	broken := maintenance.Window{ID: uuid.Must(uuid.NewV7()), PublicTitle: "Broken", Visibility: maintenance.VisibilityPublic, Cron: "0 2 * * 6", Duration: time.Hour, Timezone: "Mars/Olympus"}
	st := &pageStore{fakeStore: newFakeStore(), byPage: map[uuid.UUID][]maintenance.Window{
		page: {
			win("Later", now.Add(48*time.Hour), now.Add(50*time.Hour)),
			win("Running", now.Add(-time.Hour), now.Add(time.Hour)),
			win("Over", now.Add(-3*time.Hour), now.Add(-time.Hour)),
			win("Ends now", now.Add(-time.Hour), now),
			win("Far", now.Add(15*24*time.Hour), now.Add(15*24*time.Hour+time.Hour)),
			win("Edge", now.Add(14*24*time.Hour-time.Minute), now.Add(14*24*time.Hour+time.Hour)),
			recurring, activeRecurring, broken,
		},
		other: {win("Other page", now, now.Add(time.Hour))},
	}}
	svc := maintenance.NewService(st, nil, func() time.Time { return now }, nil, quiet)
	got, err := svc.Announcements(ctx, uuid.Must(uuid.NewV7()), page)
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		title      string
		start, end time.Time
		active     bool
	}
	want := []row{
		{"Running", now.Add(-time.Hour), now.Add(time.Hour), true},
		{"Daily", at("2026-12-01T09:30:00Z"), at("2026-12-01T10:30:00Z"), true},
		{"Later", now.Add(48 * time.Hour), now.Add(50 * time.Hour), false},
		{"Weekly", at("2026-12-05T01:00:00Z"), at("2026-12-05T03:00:00Z"), false},
		{"Edge", now.Add(14*24*time.Hour - time.Minute), now.Add(14*24*time.Hour + time.Hour), false},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d announcements %+v, want %d", len(got), got, len(want))
	}
	for i, w := range want {
		g := got[i]
		if g.Title != w.title || !g.Start.Equal(w.start) || !g.End.Equal(w.end) || g.Active != w.active {
			t.Errorf("#%d = %+v, want %+v", i, g, w)
		}
	}
	if got[0].Text != "Running text" {
		t.Fatalf("text = %q", got[0].Text)
	}
	st.err = errors.New("db down")
	if _, err := svc.Announcements(ctx, uuid.Must(uuid.NewV7()), page); err == nil {
		t.Fatal("a store failure must surface")
	}
}

// TestAnnouncementsAreCapped: at most MaxAnnouncements, the earliest.
func TestAnnouncementsAreCapped(t *testing.T) {
	now := at("2026-12-01T10:00:00Z")
	page := uuid.Must(uuid.NewV7())
	var ws []maintenance.Window
	for i := range maintenance.MaxAnnouncements + 5 {
		s := now.Add(time.Duration(maintenance.MaxAnnouncements+5-i) * time.Hour)
		ws = append(ws, maintenance.Window{ID: uuid.Must(uuid.NewV7()), PublicTitle: "w", StartsAt: ptr(s), EndsAt: ptr(s.Add(time.Hour))})
	}
	svc := maintenance.NewService(&pageStore{fakeStore: newFakeStore(), byPage: map[uuid.UUID][]maintenance.Window{page: ws}}, nil, func() time.Time { return now }, nil, quiet)
	got, err := svc.Announcements(ctx, uuid.Must(uuid.NewV7()), page)
	if err != nil || len(got) != maintenance.MaxAnnouncements || !got[0].Start.Equal(now.Add(time.Hour)) {
		t.Fatalf("got %d, first %v, %v", len(got), got[0].Start, err)
	}
}

// TestUpdateWithoutVisibilityKeepsItsAnnouncement (plan 5A-3 R4): an
// update that says nothing about visibility keeps the stored title, text
// and pages; one that says internal drops them.
func TestUpdateWithoutVisibilityKeepsItsAnnouncement(t *testing.T) {
	now := at("2026-12-01T10:00:00Z")
	store := newFakeStore()
	svc := maintenance.NewService(store, nil, func() time.Time { return now }, nil, quiet)
	org, page := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	in := maintenance.Input{Name: "db", TargetKind: maintenance.TargetOrg, StartsAt: ptr(now.Add(time.Hour)), EndsAt: ptr(now.Add(2 * time.Hour)),
		Visibility: maintenance.VisibilityPublic, PublicTitle: "Upgrade", PublicText: "Short.", PageIDs: []uuid.UUID{page}}
	w, err := svc.Create(ctx, org, uuid.Must(uuid.NewV7()), in)
	if err != nil {
		t.Fatal(err)
	}
	keep := maintenance.Input{Name: "db renamed", TargetKind: maintenance.TargetOrg, StartsAt: in.StartsAt, EndsAt: ptr(now.Add(3 * time.Hour))}
	w, err = svc.Update(ctx, org, w.ID, w.Revision, keep)
	if err != nil {
		t.Fatal(err)
	}
	if w.Name != "db renamed" || w.Visibility != maintenance.VisibilityPublic || w.PublicTitle != "Upgrade" || w.PublicText != "Short." || len(w.Pages) != 1 || w.Pages[0].ID != page {
		t.Fatalf("kept = %+v", w)
	}
	// A client that knows no visibility cannot turn a public window into
	// a silence: a silence is never public (R3; review 5A-3 #1).
	silence := keep
	silence.Reason = maintenance.ReasonSilence
	if _, err := svc.Update(ctx, org, w.ID, w.Revision, silence); !errors.Is(err, maintenance.ErrInvalidInput) {
		t.Fatalf("public window to silence without visibility = %v, want ErrInvalidInput", err)
	}
	keep.Visibility = maintenance.VisibilityInternal
	w, err = svc.Update(ctx, org, w.ID, w.Revision, keep)
	if err != nil || w.Visibility != maintenance.VisibilityInternal || w.PublicTitle != "" || len(w.Pages) != 0 {
		t.Fatalf("internal = %+v, %v", w, err)
	}
	if _, err := svc.Update(ctx, org, uuid.Must(uuid.NewV7()), 1, maintenance.Input{Name: "x", TargetKind: maintenance.TargetOrg, StartsAt: in.StartsAt, EndsAt: in.EndsAt}); !errors.Is(err, maintenance.ErrNotFound) {
		t.Fatalf("unknown window = %v", err)
	}
}

// TestAnnouncementsNameTheirWindowAndTimetable (plan 5C-3 R10): an
// announcement carries its window and a timetable that a one-off window's
// start and end, or a recurring window's cron, duration and zone, decide —
// so a recurring window's next stretch is not a change of it.
func TestAnnouncementsNameTheirWindowAndTimetable(t *testing.T) {
	now := at("2026-12-01T10:00:00Z")
	page := uuid.Must(uuid.NewV7())
	once := maintenance.Window{ID: uuid.Must(uuid.NewV7()), PublicTitle: "Once", Visibility: maintenance.VisibilityPublic, StartsAt: ptr(now.Add(time.Hour)), EndsAt: ptr(now.Add(2 * time.Hour))}
	weekly := maintenance.Window{ID: uuid.Must(uuid.NewV7()), PublicTitle: "Weekly", Visibility: maintenance.VisibilityPublic, Cron: "0 2 * * 6", Duration: 2 * time.Hour, Timezone: "Europe/Berlin"}
	st := &pageStore{fakeStore: newFakeStore(), byPage: map[uuid.UUID][]maintenance.Window{page: {once, weekly}}}
	clock := now
	svc := maintenance.NewService(st, nil, func() time.Time { return clock }, nil, quiet)
	first, err := svc.Announcements(ctx, uuid.Nil, page)
	if err != nil || len(first) != 2 {
		t.Fatalf("Announcements = %+v, %v", first, err)
	}
	if first[0].WindowID != once.ID || first[0].Timetable != "once|2026-12-01T11:00:00Z|2026-12-01T12:00:00Z" {
		t.Errorf("one-off = %+v", first[0])
	}
	if first[0].Recurring || !first[1].Recurring {
		t.Errorf("recurring flags = %v %v", first[0].Recurring, first[1].Recurring)
	}
	if first[1].WindowID != weekly.ID || first[1].Timetable != "every|0 2 * * 6|2h0m0s|Europe/Berlin" {
		t.Errorf("recurring = %+v", first[1])
	}
	clock = now.Add(8 * 24 * time.Hour)
	later, err := svc.Announcements(ctx, uuid.Nil, page)
	if err != nil || len(later) != 1 || later[0].Timetable != first[1].Timetable || later[0].Start.Equal(first[1].Start) {
		t.Fatalf("a week later = %+v, %v", later, err)
	}
}
