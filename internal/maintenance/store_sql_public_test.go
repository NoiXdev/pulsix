package maintenance_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/maintenance"
)

func seedPage(t *testing.T, d *db.DB, org uuid.UUID, slug, name string) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	if _, err := d.Pool().Exec(ctx, `INSERT INTO status_pages (id, org_id, slug, name) VALUES ($1, $2, $3, $4)`, id, org, slug, name); err != nil {
		t.Fatal(err)
	}
	return id
}

func publicWindow(org uuid.UUID, pages ...uuid.UUID) maintenance.Window {
	start, end := at("2026-12-02T10:00:00Z"), at("2026-12-02T12:00:00Z")
	refs := make([]maintenance.PageRef, len(pages))
	for i, p := range pages {
		refs[i] = maintenance.PageRef{ID: p}
	}
	return maintenance.Window{
		ID: uuid.Must(uuid.NewV7()), OrgID: org, Name: "db " + uuid.NewString(), TargetKind: maintenance.TargetOrg, StartsAt: &start, EndsAt: &end,
		Visibility: maintenance.VisibilityPublic, PublicTitle: "Database upgrade", PublicText: "Line one\nLine two", Pages: refs,
	}
}

// TestSQLStoreLinks (plan 5A-3 R2, R6): a public window's pages are
// written with it and read back with their names, replaced by an update,
// and gone when it becomes internal; the page's public list carries only
// public maintenance windows.
func TestSQLStoreLinks(t *testing.T) {
	d := testdb.Open(t)
	org, host := seedHost(t, d, "maint-links")
	st := maintenance.NewSQLStore(d)
	scoped := db.WithOrgScope(ctx, org)
	pa, pb := seedPage(t, d, org, "page-b", "B page"), seedPage(t, d, org, "page-a", "A page")
	w, err := st.Create(scoped, publicWindow(org, pa, pb))
	if err != nil {
		t.Fatal(err)
	}
	if w.Visibility != maintenance.VisibilityPublic || w.PublicTitle != "Database upgrade" || w.PublicText != "Line one\nLine two" {
		t.Fatalf("created = %+v", w)
	}
	if len(w.Pages) != 2 || w.Pages[0] != (maintenance.PageRef{ID: pb, Name: "A page"}) || w.Pages[1] != (maintenance.PageRef{ID: pa, Name: "B page"}) {
		t.Fatalf("pages = %+v, want A page then B page", w.Pages)
	}
	internal, err := st.Create(scoped, maintenance.Window{ID: uuid.Must(uuid.NewV7()), OrgID: org, Name: "quiet", TargetKind: maintenance.TargetHost, TargetID: &host,
		StartsAt: w.StartsAt, EndsAt: w.EndsAt})
	if err != nil || internal.Visibility != maintenance.VisibilityInternal || len(internal.Pages) != 0 {
		t.Fatalf("internal = %+v, %v", internal, err)
	}
	list, err := st.List(scoped, org)
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	for _, l := range list {
		if l.ID == w.ID && len(l.Pages) != 2 || l.ID == internal.ID && len(l.Pages) != 0 {
			t.Fatalf("listed %s with pages %+v", l.Name, l.Pages)
		}
	}
	onA, err := st.PublicWindowsForPage(scoped, org, pa, at("2026-12-01T10:00:00Z"))
	if err != nil || len(onA) != 1 || onA[0].ID != w.ID || onA[0].PublicTitle != "Database upgrade" || onA[0].Name != "" || onA[0].TargetID != nil || onA[0].Note != "" {
		t.Fatalf("on page = %+v, %v; want the public words only", onA, err)
	}

	w.Pages = []maintenance.PageRef{{ID: pa}}
	w, err = st.Update(scoped, w, w.Revision)
	if err != nil || len(w.Pages) != 1 || w.Pages[0].ID != pa {
		t.Fatalf("updated = %+v, %v", w.Pages, err)
	}
	if onB, _ := st.PublicWindowsForPage(scoped, org, pb, at("2026-12-01T10:00:00Z")); len(onB) != 0 {
		t.Fatalf("page B still lists %+v", onB)
	}
	w.Visibility, w.PublicTitle, w.PublicText, w.Pages = maintenance.VisibilityInternal, "", "", nil
	w, err = st.Update(scoped, w, w.Revision)
	if err != nil || w.Visibility != maintenance.VisibilityInternal || len(w.Pages) != 0 {
		t.Fatalf("made internal = %+v, %v", w, err)
	}
	if onA, _ := st.PublicWindowsForPage(scoped, org, pa, at("2026-12-01T10:00:00Z")); len(onA) != 0 {
		t.Fatalf("an internal window is still announced: %+v", onA)
	}
}

// TestSQLPageDeleteDropsLinks (plan 5A-3 R7): deleting a page removes its
// links; a window whose last page went stays public with no pages, and is
// announced nowhere.
func TestSQLPageDeleteDropsLinks(t *testing.T) {
	d := testdb.Open(t)
	org, _ := seedHost(t, d, "maint-pagedel")
	st := maintenance.NewSQLStore(d)
	scoped := db.WithOrgScope(ctx, org)
	page := seedPage(t, d, org, "doomed", "Doomed")
	w, err := st.Create(scoped, publicWindow(org, page))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool().Exec(ctx, `DELETE FROM status_pages WHERE id = $1`, page); err != nil {
		t.Fatal(err)
	}
	got, err := st.Get(scoped, org, w.ID)
	if err != nil || got.Visibility != maintenance.VisibilityPublic || len(got.Pages) != 0 {
		t.Fatalf("after the page's delete = %+v, %v", got, err)
	}
	var links int
	if err := d.Pool().QueryRow(ctx, `SELECT count(*) FROM maintenance_window_pages WHERE window_id = $1`, w.ID).Scan(&links); err != nil || links != 0 {
		t.Fatalf("links = %d, %v", links, err)
	}
}

// TestSQLLinksRefuseAnotherOrgsPage (plan 5A-3 R2, R6): a page of another
// organization is ErrInvalidInput, and nothing of the window is written.
func TestSQLLinksRefuseAnotherOrgsPage(t *testing.T) {
	d := testdb.Open(t)
	org, _ := seedHost(t, d, "maint-mine")
	other, _ := seedHost(t, d, "maint-theirs")
	st := maintenance.NewSQLStore(d)
	scoped := db.WithOrgScope(ctx, org)
	mine, theirs := seedPage(t, d, org, "mine-page", "Mine"), seedPage(t, d, other, "their-page", "Theirs")
	w := publicWindow(org, mine, theirs)
	if _, err := st.Create(scoped, w); !errors.Is(err, maintenance.ErrInvalidInput) {
		t.Fatalf("create with another organization's page = %v", err)
	}
	if _, err := st.Get(scoped, org, w.ID); !errors.Is(err, maintenance.ErrNotFound) {
		t.Fatalf("the refused window was written: %v", err)
	}
	ok, err := st.Create(scoped, publicWindow(org, mine))
	if err != nil {
		t.Fatal(err)
	}
	ok.Pages = []maintenance.PageRef{{ID: theirs}}
	if _, err := st.Update(scoped, ok, ok.Revision); !errors.Is(err, maintenance.ErrInvalidInput) {
		t.Fatalf("update with another organization's page = %v", err)
	}
	if got, _ := st.Get(scoped, org, ok.ID); got.Revision != ok.Revision || len(got.Pages) != 1 || got.Pages[0].ID != mine {
		t.Fatalf("the refused update changed the window: %+v", got)
	}
}

// TestSQLPublicWindowsSkipEnded (fix round 1, R15): the page's read leaves
// out a one-off window that ended by now, so years of ended announcements
// cost a render nothing; running, coming and recurring windows come back.
func TestSQLPublicWindowsSkipEnded(t *testing.T) {
	d := testdb.Open(t)
	org, _ := seedHost(t, d, "maint-ended")
	st := maintenance.NewSQLStore(d)
	scoped := db.WithOrgScope(ctx, org)
	page := seedPage(t, d, org, "ended-page", "Ended")
	now := at("2026-12-01T10:00:00Z")
	mk := func(name string, start, end time.Time) uuid.UUID {
		t.Helper()
		w := publicWindow(org, page)
		w.Name, w.StartsAt, w.EndsAt = name, &start, &end
		if _, err := st.Create(scoped, w); err != nil {
			t.Fatal(err)
		}
		return w.ID
	}
	mk("ended", now.Add(-3*time.Hour), now.Add(-time.Hour))
	mk("ends now", now.Add(-time.Hour), now)
	running := mk("running", now.Add(-time.Hour), now.Add(time.Hour))
	coming := mk("coming", now.Add(time.Hour), now.Add(2*time.Hour))
	rec := publicWindow(org, page)
	rec.Name, rec.StartsAt, rec.EndsAt, rec.Cron, rec.Duration, rec.Timezone = "weekly", nil, nil, "0 2 * * 6", time.Hour, "UTC"
	if _, err := st.Create(scoped, rec); err != nil {
		t.Fatal(err)
	}
	got, err := st.PublicWindowsForPage(scoped, org, page, now)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[uuid.UUID]bool{}
	for _, w := range got {
		ids[w.ID] = true
	}
	if len(got) != 3 || !ids[running] || !ids[coming] || !ids[rec.ID] {
		t.Fatalf("read %d windows %v, want running, coming and the recurring one", len(got), ids)
	}
}

// TestSQLUpdateKeepsPagesInItsTransaction (fix round 1, R16): an update
// that keeps the announcement carries the links over inside the store's
// transaction, so a page deleted after the service read the window is
// neither re-inserted nor refused.
func TestSQLUpdateKeepsPagesInItsTransaction(t *testing.T) {
	d := testdb.Open(t)
	org, _ := seedHost(t, d, "maint-keep")
	st := maintenance.NewSQLStore(d)
	scoped := db.WithOrgScope(ctx, org)
	gone, stays := seedPage(t, d, org, "gone-page", "Gone"), seedPage(t, d, org, "stays-page", "Stays")
	w, err := st.Create(scoped, publicWindow(org, gone, stays))
	if err != nil {
		t.Fatal(err)
	}
	stale := w // what the service read
	if _, err := d.Pool().Exec(ctx, `DELETE FROM status_pages WHERE id = $1`, gone); err != nil {
		t.Fatal(err)
	}
	stale.Name, stale.KeepPages = "renamed", true
	got, err := st.Update(scoped, stale, stale.Revision)
	if err != nil {
		t.Fatalf("keep update after a page's delete = %v", err)
	}
	if got.Name != "renamed" || len(got.Pages) != 1 || got.Pages[0].ID != stays {
		t.Fatalf("kept = %+v", got)
	}
}

// TestSQLUpdateKeepsLinkTimes (status page subscriptions, fix round 1,
// M2): an update that keeps a page keeps its link time, which the page's
// public read returns.
func TestSQLUpdateKeepsLinkTimes(t *testing.T) {
	d := testdb.Open(t)
	org, _ := seedHost(t, d, "maint-linktime")
	st := maintenance.NewSQLStore(d)
	scoped := db.WithOrgScope(ctx, org)
	pa, pb := seedPage(t, d, org, "page-lt-a", "A"), seedPage(t, d, org, "page-lt-b", "B")
	w, err := st.Create(scoped, publicWindow(org, pa))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool().Exec(ctx, `UPDATE maintenance_window_pages SET created_at = '2026-11-01T00:00:00Z' WHERE window_id = $1`, w.ID); err != nil {
		t.Fatal(err)
	}
	w.Pages = []maintenance.PageRef{{ID: pa}, {ID: pb}}
	if _, err := st.Update(scoped, w, w.Revision); err != nil {
		t.Fatal(err)
	}
	onA, err := st.PublicWindowsForPage(scoped, org, pa, at("2026-12-01T10:00:00Z"))
	if err != nil || len(onA) != 1 || !onA[0].LinkedAt.Equal(at("2026-11-01T00:00:00Z")) {
		t.Fatalf("page A = %+v, %v", onA, err)
	}
	onB, err := st.PublicWindowsForPage(scoped, org, pb, at("2026-12-01T10:00:00Z"))
	if err != nil || len(onB) != 1 || !onB[0].LinkedAt.After(at("2026-11-02T00:00:00Z")) {
		t.Fatalf("page B = %+v, %v", onB, err)
	}
}
