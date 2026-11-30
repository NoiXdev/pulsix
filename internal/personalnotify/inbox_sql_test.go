package personalnotify

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/notifyprefs"
)

func crits(user uuid.UUID, hosts ...string) []delivery {
	out := make([]delivery, len(hosts))
	for i, h := range hosts {
		out[i] = delivery{user: user, event: notifyprefs.EventAlertCritical, subject: Subject{Host: h, Check: "cpu", Severity: "crit"}, link: "alerts?host=x"}
	}
	return out
}

func write(t *testing.T, f fixture, org uuid.UUID, ds []delivery, at time.Time) {
	t.Helper()
	if err := writeItems(bg, gen.New(f.d), org, ds, at, seqIDs()); err != nil {
		t.Fatal(err)
	}
}

// TestBurstFoldsIntoOneSummary: two items stay single; a third within the
// window folds all three under one summary; more within the window join
// it; after the window, or once it was read, a new item starts afresh
// (plan R12).
func TestBurstFoldsIntoOneSummary(t *testing.T) {
	f := newFixture(t)
	org := f.org("burst")
	alice := f.user("burst@example.test")
	f.member(org, alice, "viewer")
	inbox := NewInbox(NewSQLStore(f.d), nil)
	t0 := time.Now().UTC().Truncate(time.Second)

	write(t, f, org, crits(alice, "a", "b"), t0)
	page, err := inbox.List(bg, alice, "burst", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || page.Unread != 2 || page.Items[0].Summary {
		t.Fatalf("two items: %+v", page)
	}
	write(t, f, org, crits(alice, "c"), t0.Add(10*time.Second))
	page, _ = inbox.List(bg, alice, "burst", 0)
	if len(page.Items) != 1 || !page.Items[0].Summary || page.Items[0].Count != 3 || len(page.Items[0].Children) != 3 || page.Unread != 1 {
		t.Fatalf("after the third: %+v", page)
	}
	if page.Items[0].Children[0].Subject.Host != "c" {
		t.Fatalf("children not newest first: %+v", page.Items[0].Children)
	}
	write(t, f, org, crits(alice, "d", "e"), t0.Add(50*time.Second))
	page, _ = inbox.List(bg, alice, "burst", 0)
	if len(page.Items) != 1 || page.Items[0].Count != 5 {
		t.Fatalf("joined: %+v", page.Items)
	}
	// The window is measured from the summary's last child.
	write(t, f, org, crits(alice, "f"), t0.Add(50*time.Second+BurstWindow+time.Second))
	page, _ = inbox.List(bg, alice, "burst", 0)
	if len(page.Items) != 2 || page.Items[0].Summary || page.Unread != 2 {
		t.Fatalf("after the window: %+v", page.Items)
	}
	// A summary once read takes nothing more.
	if err := inbox.MarkAllRead(bg, alice, "burst"); err != nil {
		t.Fatal(err)
	}
	write(t, f, org, crits(alice, "g"), t0.Add(50*time.Second+BurstWindow+2*time.Second))
	page, _ = inbox.List(bg, alice, "burst", 0)
	if page.Unread != 1 || page.Items[0].Summary || page.Items[0].Subject.Host != "g" {
		t.Fatalf("after read: %+v", page)
	}
	// Another event never joins.
	other := []delivery{{user: alice, event: notifyprefs.EventAlertWarning, subject: Subject{Host: "h"}}}
	write(t, f, org, other, t0.Add(50*time.Second+BurstWindow+3*time.Second))
	if n := f.count(`SELECT count(*) FROM personal_notify_items WHERE user_id = $1 AND event = 'alert_warning' AND parent_id IS NULL`, alice); n != 1 {
		t.Fatalf("warning items = %d", n)
	}
}

// TestBurstOfManyAtOnce: a burst arriving in one tick is one summary.
func TestBurstOfManyAtOnce(t *testing.T) {
	f := newFixture(t)
	org := f.org("many")
	alice := f.user("many@example.test")
	f.member(org, alice, "viewer")
	hosts := make([]string, 37)
	for i := range hosts {
		hosts[i] = "h"
	}
	write(t, f, org, crits(alice, hosts...), time.Now())
	page, err := NewInbox(NewSQLStore(f.d), nil).List(bg, alice, "many", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].Count != 37 || len(page.Items[0].Children) != MaxChildren {
		t.Fatalf("burst: %d items, count %d, children %d", len(page.Items), page.Items[0].Count, len(page.Items[0].Children))
	}
}

// TestInboxCountsAndReads: the count is the current organization's; the
// others are listed by name; reading one item and all items; another
// person's item is not found; a non-member organization is not found.
func TestInboxCountsAndReads(t *testing.T) {
	f := newFixture(t)
	a, b, c := f.org("ca"), f.org("cb"), f.org("cc")
	alice, bob := f.user("ca@example.test"), f.user("cb@example.test")
	f.member(a, alice, "viewer")
	f.member(b, alice, "viewer")
	f.member(c, alice, "viewer")
	f.member(a, bob, "viewer")
	now := time.Now()
	write(t, f, a, crits(alice, "a1"), now)
	write(t, f, b, crits(alice, "b1", "b2"), now)
	write(t, f, a, crits(bob, "x"), now)
	inbox := NewInbox(NewSQLStore(f.d), nil)
	counts, err := inbox.Unread(bg, alice, "ca")
	if err != nil {
		t.Fatal(err)
	}
	if counts.Unread != 1 || len(counts.Others) != 1 || counts.Others[0].Slug != "cb" || counts.Others[0].Count != 2 {
		t.Fatalf("counts = %+v", counts)
	}
	page, _ := inbox.List(bg, alice, "ca", 0)
	if err := inbox.MarkRead(bg, alice, page.Items[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := inbox.MarkRead(bg, alice, page.Items[0].ID); err != nil {
		t.Fatalf("reading twice: %v", err)
	}
	bobs, _ := inbox.List(bg, bob, "ca", 0)
	if err := inbox.MarkRead(bg, alice, bobs.Items[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another person's item: %v", err)
	}
	if bobs.Unread != 1 {
		t.Fatalf("bob's count = %d", bobs.Unread)
	}
	if err := inbox.MarkAllRead(bg, alice, "cb"); err != nil {
		t.Fatal(err)
	}
	counts, _ = inbox.Unread(bg, alice, "ca")
	if counts.Unread != 0 || len(counts.Others) != 0 {
		t.Fatalf("after reading = %+v", counts)
	}
	if _, err := inbox.Unread(bg, bob, "cb"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a foreign organization: %v", err)
	}
}

// TestListHidesItemsTheRoleNoLongerAllows: an operator demoted to viewer
// no longer sees or counts run request items (plan R11); leaving the
// organization removes the items.
func TestListHidesItemsTheRoleNoLongerAllows(t *testing.T) {
	f := newFixture(t)
	org := f.org("demote")
	alice := f.user("demote@example.test")
	f.member(org, alice, "operator")
	write(t, f, org, []delivery{{user: alice, event: notifyprefs.EventRunRequestWaiting, subject: Subject{RequestKind: "run"}}}, time.Now())
	inbox := NewInbox(NewSQLStore(f.d), nil)
	if page, _ := inbox.List(bg, alice, "demote", 0); len(page.Items) != 1 || page.Unread != 1 {
		t.Fatalf("operator: %+v", page)
	}
	f.exec(`UPDATE org_memberships SET role = 'viewer' WHERE org_id = $1 AND user_id = $2`, org, alice)
	if page, _ := inbox.List(bg, alice, "demote", 0); len(page.Items) != 0 || page.Unread != 0 {
		t.Fatalf("viewer: %+v", page)
	}
	f.exec(`DELETE FROM org_memberships WHERE org_id = $1 AND user_id = $2`, org, alice)
	if n := f.count(`SELECT count(*) FROM personal_notify_items WHERE user_id = $1`, alice); n != 0 {
		t.Fatalf("items after leaving = %d", n)
	}
}

// TestReaperKeepsThirtyDays: items whose last activity is older than the
// retention go with their children; newer ones and a summary that took a
// child recently stay.
func TestReaperKeepsThirtyDays(t *testing.T) {
	f := newFixture(t)
	org := f.org("reap")
	alice := f.user("reap@example.test")
	f.member(org, alice, "viewer")
	now := time.Now()
	write(t, f, org, crits(alice, "old1", "old2", "old3"), now.Add(-Retention-time.Hour))
	write(t, f, org, crits(alice, "new"), now)
	f.exec(`INSERT INTO personal_notify_queue (org_id, event, created_at) VALUES ($1, 'run_failed', now() - interval '2 days')`, org)
	if err := NewReaper(gen.New(f.d), nil, 0, func() time.Time { return now }, nil).Sweep(bg); err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT count(*) FROM personal_notify_items WHERE user_id = $1`, alice); n != 1 {
		t.Fatalf("items left = %d, want 1", n)
	}
	if n := f.count(`SELECT count(*) FROM personal_notify_queue`); n != 0 {
		t.Fatalf("queue rows left = %d", n)
	}
}
