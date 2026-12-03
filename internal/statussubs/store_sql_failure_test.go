package statussubs

import (
	"context"
	"errors"
	"strings"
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
		want string // the store's own wrap prefix; "" where it returns the driver's error as is
		call func() error
	}{
		{"Page", "read status page: ", func() error { _, err := s.Page(dead, w.org, w.page); return err }},
		{"SetSettings", "set status page subscriptions: ", func() error { return s.SetSettings(dead, w.org, w.page, true, "") }},
		{"Counts", "count status page subscribers: ", func() error { _, _, err := s.Counts(dead, w.org, w.page); return err }},
		{"List", "list status page subscribers: ", func() error { _, err := s.List(dead, w.org, w.page, 10); return err }},
		{"Remove", "remove status page subscriber: ", func() error { return s.Remove(dead, w.org, w.page, id) }},
		{"SubscribablePage by slug", "find status page: ", func() error { _, _, err := s.SubscribablePage(dead, Target{Slug: w.slug}); return err }},
		{"SubscribablePage by domain", "find status page: ", func() error {
			_, _, err := s.SubscribablePage(dead, Target{Domain: "status.example.test", PageID: w.page})
			return err
		}},
		{"LockSubscriber", "read subscriber: ", func() error { _, err := s.LockSubscriber(dead, w.org, w.page, "a@example.test"); return err }},
		{"InsertSubscriber", "add subscriber: ", func() error {
			_, err := s.InsertSubscriber(dead, NewSubscriber{OrgID: w.org, PageID: w.page, ID: id, Email: "a@example.test", Now: now, Expires: now})
			return err
		}},
		{"RenewSubscriber", "renew subscriber: ", func() error { return s.RenewSubscriber(dead, w.org, id, nil, nil, now, now) }},
		{"QueueConfirmMail", "drop unsent confirmation mails: ", func() error { return s.QueueConfirmMail(dead, w.org, id, id) }},
		{"FindByConfirmHash", "find confirmation link: ", func() error { _, err := s.FindByConfirmHash(dead, []byte("h")); return err }},
		{"Confirm", "confirm subscriber: ", func() error { _, err := s.Confirm(dead, id, []byte("h"), now); return err }},
		{"FindByUnsubscribeHash", "find unsubscribe link: ", func() error { _, _, err := s.FindByUnsubscribeHash(dead, []byte("h")); return err }},
		{"DeleteSubscriber", "delete subscriber: ", func() error { return s.DeleteSubscriber(dead, id) }},
		{"SubscribedPages", "list subscribed status pages: ", func() error { _, err := s.SubscribedPages(dead); return err }},
		{"PendingIncidentEvents", "list incident updates to fan out: ", func() error { _, err := s.PendingIncidentEvents(dead, now, 10); return err }},
		{"FanOutIncidentUpdate", "fan out incident update: ", func() error {
			return s.FanOutIncidentUpdate(dead, IncidentEvent{PageKey: key, IncidentID: id, UpdateID: id, At: now}, time.Minute)
		}},
		{"Announced", "list announced maintenance: ", func() error { _, err := s.Announced(dead, w.org, w.page); return err }},
		{"FanOutAnnouncement", "fan out announcement: ", func() error {
			return s.FanOutAnnouncement(dead, key, AnnouncedRecord{WindowID: id, Fingerprint: "f"}, "announced", time.Minute)
		}},
		{"Cleanup", "delete expired subscribers: ", func() error { return s.Cleanup(dead, now, now, now) }},
		{"Claim", "claim subscription mails: ", func() error { _, err := s.Claim(dead, time.Minute, 8); return err }},
		{"MailContext", "read subscription mail context: ", func() error { _, err := s.MailContext(dead, w.org, id); return err }},
		{"Rekey", "rekey subscriber: ", func() error { return s.Rekey(dead, w.org, id, []byte("h")) }},
		{"Incident", "read incident: ", func() error { _, err := s.Incident(dead, w.org, id, w.page); return err }},
		{"IncidentUpdates", "read incident updates: ", func() error { _, err := s.IncidentUpdates(dead, w.org, id, []uuid.UUID{id}, 10); return err }},
		{"Complete", "record a subscription mail sent: ", func() error { return s.Complete(dead, m) }},
		{"Retry", "reschedule a subscription mail: ", func() error { return s.Retry(dead, m, time.Minute, "500") }},
		{"End", "end a subscription mail: ", func() error { return s.End(dead, m, mailFailed, "500") }},
		{"FailStuck", "fail stuck subscription mails: ", func() error { _, err := s.FailStuck(dead); return err }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.call()
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tt.want) {
				t.Fatalf("error = %v, want one wrapping context.Canceled behind %q", err, tt.want)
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
