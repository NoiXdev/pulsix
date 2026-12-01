package statussubs

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/statuspages"
)

// TestEnableRefusedWithoutMail (plan R9): turning subscriptions on needs
// mail settings and a public address; keeping them on or turning them
// off does not.
func TestEnableRefusedWithoutMail(t *testing.T) {
	w := newWorld(t, "admin-enable")
	off := w.newPage(t, "admin-enable-off", true, false)
	noMail := NewService(Deps{Store: w.store, Keys: w.keys, Mail: mailCheck{false}, Addresses: w.addr, Now: w.clock.Now})
	var u *UnavailableError
	if _, _, _, err := noMail.SetSettings(w.ctx, w.org, off, true, ""); !errors.As(err, &u) || u.Reason != ReasonMailNotConfigured || !errors.Is(err, ErrUnavailable) {
		t.Fatalf("without mail: %v", err)
	}
	noAddr := NewService(Deps{Store: w.store, Keys: w.keys, Mail: mailCheck{true}, Addresses: statuspages.Addresses{}, Now: w.clock.Now})
	if _, _, _, err := noAddr.SetSettings(w.ctx, w.org, off, true, ""); !errors.As(err, &u) || u.Reason != ReasonNoAddress {
		t.Fatalf("without an address: %v", err)
	}
	if _, before, after, err := noMail.SetSettings(w.ctx, w.org, w.page, true, " https://example.com/privacy "); err != nil || !before.Enabled || after.PrivacyURL != "https://example.com/privacy" {
		t.Fatalf("keeping it on: %+v %+v %v", before, after, err)
	}
	if _, _, after, err := noMail.SetSettings(w.ctx, w.org, w.page, false, ""); err != nil || after.Enabled || after.Available {
		t.Fatalf("turning it off: %+v %v", after, err)
	}
	if _, _, _, err := w.svc.SetSettings(w.ctx, w.org, off, true, "javascript:alert(1)"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad privacy link: %v", err)
	}
	if _, _, _, err := w.svc.SetSettings(w.ctx, w.org, uuid.Must(uuid.NewV7()), true, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown page: %v", err)
	}
	if _, st, err := w.svc.Settings(w.ctx, w.org, off); err != nil || st.Enabled || !st.Available {
		t.Fatalf("Settings = %+v %v", st, err)
	}
}

// TestSubscribersListAndRemove (plan R14).
func TestSubscribersListAndRemove(t *testing.T) {
	w := newWorld(t, "admin-list")
	a := w.confirmed(t, "a@example.com")
	w.clock.add(time.Second)
	w.subscribe(t, "b@example.com")
	_, list, err := w.svc.Subscribers(w.ctx, w.org, w.page)
	if err != nil || len(list) != 2 || list[0].Email != "b@example.com" || list[0].State() != "pending" || list[1].State() != "confirmed" {
		t.Fatalf("Subscribers = %+v %v", list, err)
	}
	_, st, err := w.svc.Remove(w.ctx, w.org, w.page, a)
	if err != nil || st.Confirmed != 0 || st.Pending != 1 {
		t.Fatalf("Remove = %+v %v", st, err)
	}
	if _, _, err := w.svc.Remove(w.ctx, w.org, w.page, a); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second Remove = %v", err)
	}
	stranger := uuid.Must(uuid.NewV7())
	if _, _, err := w.svc.Subscribers(db.WithOrgScope(bg, stranger), stranger, w.page); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another organization's page: %v", err)
	}
}

// TestNormalizePrivacyURL (plan R9).
func TestNormalizePrivacyURL(t *testing.T) {
	for _, c := range []struct{ in, want string }{{"", ""}, {"\thttps://a.example/p ", "https://a.example/p"}, {"http://a.example", "http://a.example"}} {
		if got, err := NormalizePrivacyURL(c.in); err != nil || got != c.want {
			t.Errorf("%q = %q %v", c.in, got, err)
		}
	}
	for _, in := range []string{"a.example/p", "ftp://a.example", "https://", "https://u:p@a.example", "https://a.example/a b", "javascript:alert(1)", "https://a.example/" + string(make([]byte, 600))} {
		if _, err := NormalizePrivacyURL(in); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%q accepted", in)
		}
	}
}
