package statussubs

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
)

// TestSQLSubscribeStates (plan R4): a new address gets a pending row and
// one confirmation mail; again within 10 minutes nothing; after 10 minutes
// a new link and one mail in place of the unsent one; a confirmed address
// nothing. Case does not make another address.
func TestSQLSubscribeStates(t *testing.T) {
	w := newWorld(t, "subs-states")
	mails := func() int {
		return w.count(t, `SELECT count(*) FROM status_page_mails WHERE kind = 'confirm' AND status = 'pending'`)
	}
	id, nonce := w.subscribe(t, "Reader@Example.com")
	if n := w.count(t, `SELECT count(*) FROM status_page_subscribers WHERE confirmed_at IS NULL`); n != 1 || mails() != 1 {
		t.Fatalf("after subscribe: %d pending, %d mails", n, mails())
	}
	w.clock.add(9 * time.Minute)
	id2, nonce2 := w.subscribe(t, "reader@EXAMPLE.com")
	if id2 != id || !bytes.Equal(nonce2, nonce) || mails() != 1 {
		t.Fatalf("within 10 min: id %v nonce changed %v mails %d", id2 == id, !bytes.Equal(nonce2, nonce), mails())
	}
	w.clock.add(2 * time.Minute)
	_, nonce3 := w.subscribe(t, "Reader@Example.com")
	if bytes.Equal(nonce3, nonce) || mails() != 1 {
		t.Fatalf("after 10 min: nonce kept %v, %d mails", bytes.Equal(nonce3, nonce), mails())
	}
	if _, ok, _ := w.svc.Confirm(bg, w.keys.ConfirmToken(id, nonce)); ok {
		t.Fatal("the replaced link still confirms")
	}
	if name, ok, err := w.svc.Confirm(bg, w.keys.ConfirmToken(id, nonce3)); err != nil || !ok || name != "Status subs-states" {
		t.Fatalf("Confirm = %q %v %v", name, ok, err)
	}
	w.exec(t, `DELETE FROM status_page_mails`)
	w.clock.add(time.Hour)
	w.subscribe(t, "reader@example.com")
	if mails() != 0 || w.count(t, `SELECT count(*) FROM status_page_subscribers`) != 1 {
		t.Fatal("a confirmed address got another mail or row")
	}

	if err := w.svc.Subscribe(bg, Target{Slug: w.slug}, "not an address"); !errors.Is(err, ErrInvalidAddress) {
		t.Fatalf("invalid address: %v", err)
	}
	off := w.newPage(t, "subs-off", true, false)
	hidden := w.newPage(t, "subs-hidden", false, true)
	_, _ = off, hidden
	for _, slug := range []string{"subs-off", "subs-hidden", "subs-none"} {
		if err := w.svc.Subscribe(bg, Target{Slug: slug}, "a@example.com"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: %v", slug, err)
		}
	}
}

// TestConfirmIsSingleUseAndExpires (plan R5).
func TestConfirmIsSingleUseAndExpires(t *testing.T) {
	w := newWorld(t, "subs-confirm")
	id, nonce := w.subscribe(t, "a@example.com")
	tok := w.keys.ConfirmToken(id, nonce)
	if _, ok, err := w.svc.Confirm(bg, tok); !ok || err != nil {
		t.Fatalf("first Confirm = %v %v", ok, err)
	}
	if _, ok, _ := w.svc.Confirm(bg, tok); ok {
		t.Fatal("a link confirmed twice")
	}
	id, nonce = w.subscribe(t, "b@example.com")
	w.clock.add(ConfirmValidity)
	if _, ok, _ := w.svc.Confirm(bg, w.keys.ConfirmToken(id, nonce)); ok {
		t.Fatal("an expired link confirmed")
	}
	for _, bad := range []string{"", "junk", strings.Repeat("A", 43)} {
		if _, ok, err := w.svc.Confirm(bg, bad); ok || err != nil {
			t.Fatalf("Confirm(%q) = %v %v", bad, ok, err)
		}
	}
	// The round deletes the expired pending address.
	w.tick(t)
	if n := w.count(t, `SELECT count(*) FROM status_page_subscribers`); n != 1 {
		t.Fatalf("%d subscribers after the cleanup, want the confirmed one", n)
	}
}

// TestUnsubscribe (plan R5): the link deletes the subscriber and its
// unsent mails; an unknown link is no error.
func TestUnsubscribe(t *testing.T) {
	w := newWorld(t, "subs-unsub")
	id := w.confirmed(t, "a@example.com")
	other := w.confirmed(t, "b@example.com")
	inc, _ := w.incident(t, "Down", w.clock.Now())
	_ = inc
	w.tick(t)
	if n := w.count(t, `SELECT count(*) FROM status_page_mails`); n != 2 {
		t.Fatalf("%d mails, want 2", n)
	}
	if done, err := w.svc.Unsubscribe(bg, w.keys.UnsubscribeToken(id)); err != nil || !done {
		t.Fatal(err)
	}
	if n := w.count(t, `SELECT count(*) FROM status_page_subscribers WHERE id = $1`, id); n != 0 {
		t.Fatal("still subscribed")
	}
	if n := w.count(t, `SELECT count(*) FROM status_page_mails`); n != 1 {
		t.Fatalf("%d mails, want the other subscriber's", n)
	}
	for _, tok := range []string{w.keys.UnsubscribeToken(id), "junk", DeriveKeys([32]byte{1}).UnsubscribeToken(other)} {
		if done, err := w.svc.Unsubscribe(bg, tok); err != nil || done {
			t.Fatalf("Unsubscribe(%q) = %v %v", tok, done, err)
		}
	}
	if n := w.count(t, `SELECT count(*) FROM status_page_subscribers WHERE id = $1`, other); n != 1 {
		t.Fatal("another key's token unsubscribed someone")
	}
}

// TestTokensAreDerivedNotStored (plan R2): no token, encoded or raw,
// appears in any row of the subscription tables.
func TestTokensAreDerivedNotStored(t *testing.T) {
	w := newWorld(t, "subs-tokens")
	id, nonce := w.subscribe(t, "a@example.com")
	confirm := w.keys.ConfirmToken(id, nonce)
	unsub := w.keys.UnsubscribeToken(id)
	w.due(t)
	if _, err := w.disp.Tick(bg); err != nil {
		t.Fatal(err)
	}
	if got := w.sender.take(); len(got) != 1 || !strings.Contains(got[0].body, confirm) {
		t.Fatalf("confirmation mail = %+v", got)
	}
	var dump string
	if err := w.d.Pool().QueryRow(bg, `SELECT concat_ws('|',
		(SELECT string_agg(t::text, '|') FROM status_page_subscribers t),
		(SELECT string_agg(t::text, '|') FROM status_page_mails t),
		(SELECT string_agg(encode(nonce, 'hex') || encode(coalesce(confirm_hash, ''), 'hex') || encode(unsubscribe_hash, 'hex'), '|') FROM status_page_subscribers))`).Scan(&dump); err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{confirm, unsub} {
		raw, _ := enc.DecodeString(tok)
		if strings.Contains(dump, tok) || strings.Contains(dump, hexOf(raw)) {
			t.Fatalf("token %s is stored", tok)
		}
	}
}

func hexOf(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, 2*len(b))
	for _, c := range b {
		out = append(out, digits[c>>4], digits[c&15])
	}
	return string(out)
}

// TestRenewalSupersedesARetryingConfirmation (fix round 1, M3): a
// confirmation mail waiting for its retry is dropped when the address asks
// again, so one mail goes out, with the new link.
func TestRenewalSupersedesARetryingConfirmation(t *testing.T) {
	w := newWorld(t, "subs-retrying")
	w.subscribe(t, "a@example.com")
	w.sender.err = errors.New("421 try again later")
	w.dispatch(t)
	if n := w.count(t, `SELECT count(*) FROM status_page_mails WHERE status = 'pending' AND attempts = 1`); n != 1 {
		t.Fatalf("%d retrying mails, want 1", n)
	}
	w.sender.err = nil
	w.clock.add(ConfirmResend + time.Second)
	id, nonce := w.subscribe(t, "a@example.com")
	got := w.dispatch(t)
	if len(got) != 1 || !strings.Contains(got[0].body, w.keys.ConfirmToken(id, nonce)) {
		t.Fatalf("sent %d mails: %+v", len(got), got)
	}
}

// TestNewConfirmationRevokesOldLink (plan Review Focus; fix round 1, M5):
// asking again after 10 minutes sends a new link and the old one stops
// confirming; the new one confirms.
func TestNewConfirmationRevokesOldLink(t *testing.T) {
	w := newWorld(t, "subs-revoke")
	id, first := w.subscribe(t, "a@example.com")
	w.clock.add(ConfirmResend)
	_, second := w.subscribe(t, "a@example.com")
	if bytes.Equal(first, second) {
		t.Fatal("no new link")
	}
	if _, ok, err := w.svc.Confirm(bg, w.keys.ConfirmToken(id, first)); ok || err != nil {
		t.Fatalf("old link = %v %v", ok, err)
	}
	if _, ok, err := w.svc.Confirm(bg, w.keys.ConfirmToken(id, second)); !ok || err != nil {
		t.Fatalf("new link = %v %v", ok, err)
	}
}
