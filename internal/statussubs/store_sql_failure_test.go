package statussubs

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestSQLStoreSurfacesDatabaseFailures: every store call hands a database
// failure back (wrapped, so errors.Is finds it) instead of an empty
// success: an empty claim, a zero count or a "not confirmed" that the
// service would act on.
func TestSQLStoreSurfacesDatabaseFailures(t *testing.T) {
	w := newWorld(t, "subs-failures")
	s := w.store
	dead, cancel := context.WithCancel(bg)
	cancel()
	id, now := uuid.New(), time.Now()
	key := PageKey{OrgID: w.org, PageID: w.page}
	m := ClaimedMail{ID: id, OrgID: w.org, SubscriberID: id}

	tests := []struct {
		name string
		call func() error
	}{
		{"Page", func() error { _, err := s.Page(dead, w.org, w.page); return err }},
		{"SetSettings", func() error { return s.SetSettings(dead, w.org, w.page, true, "") }},
		{"Counts", func() error { _, _, err := s.Counts(dead, w.org, w.page); return err }},
		{"List", func() error { _, err := s.List(dead, w.org, w.page, 10); return err }},
		{"Remove", func() error { return s.Remove(dead, w.org, w.page, id) }},
		{"SubscribablePage by slug", func() error { _, _, err := s.SubscribablePage(dead, Target{Slug: w.slug}); return err }},
		{"SubscribablePage by domain", func() error {
			_, _, err := s.SubscribablePage(dead, Target{Domain: "status.example.test", PageID: w.page})
			return err
		}},
		{"LockSubscriber", func() error { _, err := s.LockSubscriber(dead, w.org, w.page, "a@example.test"); return err }},
		{"InsertSubscriber", func() error {
			_, err := s.InsertSubscriber(dead, NewSubscriber{OrgID: w.org, PageID: w.page, ID: id, Email: "a@example.test", Now: now, Expires: now})
			return err
		}},
		{"RenewSubscriber", func() error { return s.RenewSubscriber(dead, w.org, id, nil, nil, now, now) }},
		{"QueueConfirmMail", func() error { return s.QueueConfirmMail(dead, w.org, id, id) }},
		{"FindByConfirmHash", func() error { _, err := s.FindByConfirmHash(dead, []byte("h")); return err }},
		{"Confirm", func() error { _, err := s.Confirm(dead, id, []byte("h"), now); return err }},
		{"FindByUnsubscribeHash", func() error { _, _, err := s.FindByUnsubscribeHash(dead, []byte("h")); return err }},
		{"DeleteSubscriber", func() error { return s.DeleteSubscriber(dead, id) }},
		{"SubscribedPages", func() error { _, err := s.SubscribedPages(dead); return err }},
		{"PendingIncidentEvents", func() error { _, err := s.PendingIncidentEvents(dead, now, 10); return err }},
		{"FanOutIncidentUpdate", func() error {
			return s.FanOutIncidentUpdate(dead, IncidentEvent{PageKey: key, IncidentID: id, UpdateID: id, At: now}, time.Minute)
		}},
		{"Announced", func() error { _, err := s.Announced(dead, w.org, w.page); return err }},
		{"FanOutAnnouncement", func() error {
			return s.FanOutAnnouncement(dead, key, AnnouncedRecord{WindowID: id, Fingerprint: "f"}, "announced", time.Minute)
		}},
		{"Cleanup", func() error { return s.Cleanup(dead, now, now, now) }},
		{"Claim", func() error { _, err := s.Claim(dead, time.Minute, 8); return err }},
		{"MailContext", func() error { _, err := s.MailContext(dead, w.org, id); return err }},
		{"Rekey", func() error { return s.Rekey(dead, w.org, id, []byte("h")) }},
		{"Incident", func() error { _, err := s.Incident(dead, w.org, id, w.page); return err }},
		{"IncidentUpdates", func() error { _, err := s.IncidentUpdates(dead, w.org, id, []uuid.UUID{id}, 10); return err }},
		{"Complete", func() error { return s.Complete(dead, m) }},
		{"Retry", func() error { return s.Retry(dead, m, time.Minute, "500") }},
		{"End", func() error { return s.End(dead, m, mailFailed, "500") }},
		{"FailStuck", func() error { _, err := s.FailStuck(dead); return err }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.call(); !errors.Is(err, context.Canceled) {
				t.Fatalf("error = %v, want one wrapping context.Canceled", err)
			}
		})
	}
}

func TestSQLStoreSetSettingsOfAnUnknownPageIsNotFound(t *testing.T) {
	w := newWorld(t, "subs-settings-unknown")
	if err := w.store.SetSettings(w.ctx, w.org, uuid.Must(uuid.NewV7()), true, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetSettings() error = %v, want ErrNotFound", err)
	}
}

// TestSQLStoreSubscribablePageByCustomDomain: a page served on a verified
// custom domain is found by that domain and its id; an unverified domain
// or another page's id is not.
func TestSQLStoreSubscribablePageByCustomDomain(t *testing.T) {
	w := newWorld(t, "subs-domain")
	w.exec(t, `INSERT INTO status_page_domains (org_id, page_id, domain, token, verified_at) VALUES ($1, $2, 'status.acme.test', 'abcdefghijklmnopqrstuvwxyz', now())`, w.org, w.page)
	other := w.newPage(t, "subs-domain-other", true, true)
	w.exec(t, `INSERT INTO status_page_domains (org_id, page_id, domain, token) VALUES ($1, $2, 'pending.acme.test', 'abcdefghijklmnopqrstuvwxyz')`, w.org, other)

	org, page, err := w.store.SubscribablePage(bg, Target{Domain: "status.acme.test", PageID: w.page})
	if err != nil || org != w.org || page != w.page {
		t.Fatalf("SubscribablePage() = %v, %v, %v; want the verified page", org, page, err)
	}
	for _, tgt := range []Target{
		{Domain: "status.acme.test", PageID: other},
		{Domain: "pending.acme.test", PageID: other},
	} {
		if _, _, err := w.store.SubscribablePage(bg, tgt); !errors.Is(err, ErrNotFound) {
			t.Fatalf("SubscribablePage(%+v) error = %v, want ErrNotFound", tgt, err)
		}
	}
}
