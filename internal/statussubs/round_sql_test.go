package statussubs

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestSQLRoundFansOutOncePerEvent (plan R11): an update reaches each
// confirmed subscriber once, however many rounds see it.
func TestSQLRoundFansOutOncePerEvent(t *testing.T) {
	w := newWorld(t, "round-once")
	w.confirmed(t, "a@example.com")
	w.confirmed(t, "b@example.com")
	w.subscribe(t, "pending@example.com")
	w.exec(t, `DELETE FROM status_page_mails`)
	w.clock.add(time.Second)
	w.incident(t, "Down", w.clock.Now())
	w.tick(t)
	w.tick(t)
	if n := w.count(t, `SELECT count(*) FROM status_page_mails WHERE kind = 'incident'`); n != 2 {
		t.Fatalf("%d incident mails, want 2", n)
	}
	if n := w.count(t, `SELECT count(*) FROM status_page_mails WHERE due_at > now() + interval '50 seconds'`); n != 2 {
		t.Fatalf("%d mails wait for the burst, want 2", n)
	}
}

// TestSQLRoundCoalescesBurst (plan R12): updates before the mail is
// claimed join it; one after starts the next.
func TestSQLRoundCoalescesBurst(t *testing.T) {
	w := newWorld(t, "round-burst")
	w.confirmed(t, "a@example.com")
	w.clock.add(time.Second)
	inc, first := w.incident(t, "Down", w.clock.Now())
	w.tick(t)
	second := w.update(t, inc, "identified", "Found it.", w.clock.Now().Add(10*time.Second))
	w.tick(t)
	var ids []string
	if err := w.d.Pool().QueryRow(bg, `SELECT update_ids::text[] FROM status_page_mails`).Scan(&ids); err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || ids[0] != first.String() || ids[1] != second.String() {
		t.Fatalf("update_ids = %v", ids)
	}
	w.due(t)
	if _, err := w.disp.Tick(bg); err != nil {
		t.Fatal(err)
	}
	got := w.sender.take()
	if len(got) != 1 {
		t.Fatalf("%d mails sent, want 1", len(got))
	}
	w.update(t, inc, "resolved", "Fixed.", w.clock.Now().Add(20*time.Second))
	w.tick(t)
	if n := w.count(t, `SELECT count(*) FROM status_page_mails WHERE status = 'pending'`); n != 1 {
		t.Fatalf("%d pending mails after the sent one, want 1", n)
	}
}

// TestSQLRoundSkipsLaterSubscribers (plan R10): an update made before an
// address was confirmed is not mailed to it; nor is one on a page that is
// not published or switched off.
func TestSQLRoundSkipsLaterSubscribers(t *testing.T) {
	w := newWorld(t, "round-later")
	inc, _ := w.incident(t, "Down", w.clock.Now().Add(-time.Minute))
	w.confirmed(t, "late@example.com")
	w.tick(t)
	if n := w.count(t, `SELECT count(*) FROM status_page_mails`); n != 0 {
		t.Fatalf("%d mails for an update before the confirmation", n)
	}
	w.clock.add(time.Second)
	w.exec(t, `UPDATE status_pages SET subscriptions_enabled = false WHERE id = $1`, w.page)
	w.update(t, inc, "identified", "x", w.clock.Now())
	w.tick(t)
	if n := w.count(t, `SELECT count(*) FROM status_page_mails`); n != 0 {
		t.Fatal("a switched-off page fanned out")
	}
}

// TestSQLRoundAnnouncesChangesAndStarts (plan R10): a public window is
// announced once, a change of its words is mailed, its start is mailed,
// an unchanged window is not mailed again.
func TestSQLRoundAnnouncesChangesAndStarts(t *testing.T) {
	w := newWorld(t, "round-maint")
	sub := w.confirmed(t, "a@example.com")
	now := w.clock.Now()
	win := w.window(t, "DB upgrade", now.Add(time.Hour), now.Add(2*time.Hour))
	what := func() []string {
		rows, err := w.d.Pool().Query(bg, `SELECT what FROM status_page_mails WHERE subscriber_id = $1 ORDER BY created_at`, sub)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		return out
	}
	send := func() {
		w.due(t)
		if _, err := w.disp.Tick(bg); err != nil {
			t.Fatal(err)
		}
	}
	w.tick(t)
	w.tick(t)
	if got := what(); len(got) != 1 || got[0] != WhatAnnounced {
		t.Fatalf("after announcing: %v", got)
	}
	send()
	w.exec(t, `UPDATE maintenance_windows SET public_text = 'Longer breaks.' WHERE id = $1`, win)
	w.tick(t)
	send()
	w.clock.add(time.Hour + 2*time.Minute)
	w.tick(t)
	w.tick(t)
	if got := what(); len(got) != 3 || got[1] != WhatChanged || got[2] != WhatStarted {
		t.Fatalf("after change and start: %v", got)
	}
	send()
	mails := w.sender.take()
	if len(mails) != 3 || mails[2].subject != "[Status round-maint] Maintenance started: DB upgrade" {
		t.Fatalf("sent %+v", mails)
	}
}

// TestSQLRoundRecurringWindowMailsOnce (fix round 1, I1): a recurring
// public window is announced once; its next stretches send nothing; a
// change of its text sends one "changed".
func TestSQLRoundRecurringWindowMailsOnce(t *testing.T) {
	w := newWorld(t, "round-recurring")
	sub := w.confirmed(t, "a@example.com")
	win := uuid.Must(uuid.NewV7())
	w.exec(t, `INSERT INTO maintenance_windows (id, org_id, name, target_kind, cron, duration_seconds, timezone, visibility, public_title, public_text)
		VALUES ($1, $2, 'every 10 min', 'org', '*/10 * * * *', 300, 'UTC', 'public', 'Rolling restart', 'Short breaks.')`, win, w.org)
	w.exec(t, `INSERT INTO maintenance_window_pages (org_id, window_id, page_id) VALUES ($1, $2, $3)`, w.org, win, w.page)
	mails := func() int {
		return w.count(t, `SELECT count(*) FROM status_page_mails WHERE subscriber_id = $1`, sub)
	}
	for range 4 {
		w.tick(t)
		w.dispatch(t)
		w.clock.add(5 * time.Minute)
	}
	if n := mails(); n != 1 {
		t.Fatalf("%d mails over four stretches, want the one announcement", n)
	}
	w.exec(t, `UPDATE maintenance_windows SET public_text = 'Longer breaks.' WHERE id = $1`, win)
	w.tick(t)
	if n := w.count(t, `SELECT count(*) FROM status_page_mails WHERE what = 'changed'`); n != 1 || mails() != 2 {
		t.Fatalf("after a change: %d changed, %d mails", n, mails())
	}
}
