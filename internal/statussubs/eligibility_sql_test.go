package statussubs

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestSQLRoundSkipsTheIneligiblePast (fix round 1, M2): switching
// subscriptions on, re-publishing and linking an incident send nothing for
// what happened before; what happens after is mailed.
func TestSQLRoundSkipsTheIneligiblePast(t *testing.T) {
	w := newWorld(t, "elig-incidents")
	w.confirmed(t, "a@example.com")
	mails := func() int { return w.count(t, `SELECT count(*) FROM status_page_mails`) }
	toggle := func(column string) {
		w.exec(t, `UPDATE status_pages SET `+column+` = false WHERE id = $1`, w.page)
		w.clock.t = time.Now().UTC()
		inc, _ := w.incident(t, "While off: "+column, w.clock.Now())
		w.exec(t, `UPDATE status_pages SET `+column+` = true WHERE id = $1`, w.page)
		w.tick(t)
		if n := mails(); n != 0 {
			t.Fatalf("%s: %d mails for an update made while the page could not send", column, n)
		}
		w.update(t, inc, "identified", "After.", time.Now().UTC().Add(time.Second))
		w.tick(t)
		if n := mails(); n != 1 {
			t.Fatalf("%s: %d mails for the update after, want 1", column, n)
		}
		w.exec(t, `DELETE FROM status_page_mails`)
	}
	toggle("subscriptions_enabled")
	toggle("published")

	// An incident opened elsewhere and linked to the page later: its
	// earlier updates are not news here, its later ones are.
	opened := time.Now().UTC()
	inc := uuid.Must(uuid.NewV7())
	w.exec(t, `INSERT INTO incidents (id, org_id, title, status, impact, created_at, updated_at) VALUES ($1, $2, 'Elsewhere', 'investigating', 'outage', $3, $3)`, inc, w.org, opened)
	w.update(t, inc, "investigating", "Opened.", opened)
	w.exec(t, `INSERT INTO incident_pages (org_id, incident_id, page_id, created_at) VALUES ($1, $2, $3, $4)`, w.org, inc, w.page, opened.Add(time.Second))
	w.tick(t)
	if n := mails(); n != 0 {
		t.Fatalf("%d mails for an update made before the link", n)
	}
	w.update(t, inc, "identified", "Found it.", opened.Add(2*time.Second))
	w.tick(t)
	if n := mails(); n != 1 {
		t.Fatalf("%d mails for the update after the link, want 1", n)
	}
}

// TestSQLRoundSkipsAnnouncementsOfTheIneligiblePast (fix round 1, M2):
// maintenance already on the page when it became able to send is not
// announced then; a window linked later is, and so is a later change.
func TestSQLRoundSkipsAnnouncementsOfTheIneligiblePast(t *testing.T) {
	w := newWorld(t, "elig-maint")
	sub := w.confirmed(t, "a@example.com")
	w.exec(t, `UPDATE status_pages SET subscriptions_enabled = false WHERE id = $1`, w.page)
	now := time.Now().UTC()
	w.clock.t = now
	old := w.window(t, "Before", now.Add(time.Hour), now.Add(2*time.Hour))
	w.exec(t, `UPDATE maintenance_window_pages SET created_at = now() - interval '1 minute' WHERE window_id = $1`, old)
	w.exec(t, `UPDATE status_pages SET subscriptions_enabled = true WHERE id = $1`, w.page)
	w.tick(t)
	what := func() []string {
		var out []string
		rows, err := w.d.Pool().Query(bg, `SELECT what FROM status_page_mails WHERE subscriber_id = $1 ORDER BY created_at, what`, sub)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			_ = rows.Scan(&s)
			out = append(out, s)
		}
		return out
	}
	if got := what(); len(got) != 0 {
		t.Fatalf("mails for maintenance already announced: %v", got)
	}
	w.window(t, "After", now.Add(3*time.Hour), now.Add(4*time.Hour))
	w.exec(t, `UPDATE maintenance_windows SET public_text = 'Longer breaks.' WHERE id = $1`, old)
	w.tick(t)
	if got := what(); len(got) != 2 || got[0] != WhatAnnounced && got[1] != WhatAnnounced {
		t.Fatalf("after linking and changing: %v", got)
	}
	if n := w.count(t, `SELECT count(*) FROM status_page_mails WHERE what = 'changed'`); n != 1 {
		t.Fatalf("%d changed mails, want 1", n)
	}
}
