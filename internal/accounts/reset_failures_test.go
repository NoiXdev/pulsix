package accounts_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/accounts"
	"github.com/noixdev/pulsix/internal/mail"
)

var errStore = errors.New("store down")

// failingStore is the fake store with the method named fail answering
// errStore.
type failingStore struct {
	*fakeStore
	fail string
}

func (f *failingStore) err(name string) error {
	if f.fail == name {
		return errStore
	}
	return nil
}

func (f *failingStore) LockAccount(ctx context.Context, id uuid.UUID) (accounts.LockedAccount, error) {
	if err := f.err("LockAccount"); err != nil {
		return accounts.LockedAccount{}, err
	}
	return f.fakeStore.LockAccount(ctx, id)
}

func (f *failingStore) HasSecondFactor(ctx context.Context, id uuid.UUID) (bool, error) {
	if err := f.err("HasSecondFactor"); err != nil {
		return false, err
	}
	return f.fakeStore.HasSecondFactor(ctx, id)
}

func (f *failingStore) CountResetTokensSince(ctx context.Context, id uuid.UUID, since time.Time) (int, error) {
	if err := f.err("CountResetTokensSince"); err != nil {
		return 0, err
	}
	return f.fakeStore.CountResetTokensSince(ctx, id, since)
}

func (f *failingStore) VoidResetTokens(ctx context.Context, id uuid.UUID, at time.Time) error {
	if err := f.err("VoidResetTokens"); err != nil {
		return err
	}
	return f.fakeStore.VoidResetTokens(ctx, id, at)
}

func (f *failingStore) InsertResetToken(ctx context.Context, tok accounts.ResetToken) error {
	if err := f.err("InsertResetToken"); err != nil {
		return err
	}
	return f.fakeStore.InsertResetToken(ctx, tok)
}

func (f *failingStore) NoticeRecipient(ctx context.Context, id uuid.UUID) (accounts.Recipient, error) {
	if err := f.err("NoticeRecipient"); err != nil {
		return accounts.Recipient{}, err
	}
	return f.fakeStore.NoticeRecipient(ctx, id)
}

func (f *failingStore) ResetTokenOwner(ctx context.Context, hash []byte) (uuid.UUID, error) {
	if err := f.err("ResetTokenOwner"); err != nil {
		return uuid.Nil, err
	}
	return f.fakeStore.ResetTokenOwner(ctx, hash)
}

func (f *failingStore) LockResetToken(ctx context.Context, hash []byte, id uuid.UUID, now time.Time) error {
	if err := f.err("LockResetToken"); err != nil {
		return err
	}
	return f.fakeStore.LockResetToken(ctx, hash, id, now)
}

func (f *failingStore) SetPassword(ctx context.Context, id uuid.UUID, hash string, clear bool) error {
	if err := f.err("SetPassword"); err != nil {
		return err
	}
	return f.fakeStore.SetPassword(ctx, id, hash, clear)
}

func (f *failingStore) RevokeAllSessions(ctx context.Context, id uuid.UUID) error {
	if err := f.err("RevokeAllSessions"); err != nil {
		return err
	}
	return f.fakeStore.RevokeAllSessions(ctx, id)
}

// erringMailer cannot tell whether mail is configured.
type erringMailer struct{ *fakeMailer }

func (erringMailer) Configured(context.Context) (bool, error) { return false, errStore }

type emptyReader struct{}

func (emptyReader) Read([]byte) (int, error) { return 0, errors.New("no entropy") }

// withFailing rebuilds the fixture's service over a store failing fail.
func (f *resetFixture) withFailing(fail string) *failingStore {
	fs := &failingStore{fakeStore: f.store, fail: fail}
	f.svc = accounts.NewService(fs, f.mailer, "https://pulsix.example", func() time.Time { return *f.clock }, &cyclingReader{},
		accounts.WithLogger(slog.New(slog.NewTextHandler(f.logs, nil))))
	return fs
}

// TestResetFlowsNameTheFailingStep: each store step of a reset request and
// of redeeming a token fails in turn; the flow answers behind that step's
// text, sends no mail, and a failed redemption leaves the password and
// sessions as they were.
func TestResetFlowsNameTheFailingStep(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct{ fail, want string }{
		{"LockAccount", "lock account: "},
		{"HasSecondFactor", "check second factor: "},
		{"CountResetTokensSince", "count reset tokens: "},
		{"VoidResetTokens", "void reset tokens: "},
		{"InsertResetToken", "insert reset token: "},
		{"NoticeRecipient", "read recipient: "},
	} {
		t.Run("request/"+c.fail, func(t *testing.T) {
			f := newResetFixture()
			f.withFailing(c.fail)
			err := accounts.RequestResetNow(f.svc, ctx, "person@example.test")
			if !errors.Is(err, errStore) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want errStore behind %q", err, c.want)
			}
			if len(f.mailer.sent) != 0 {
				t.Fatal("a mail went out")
			}
		})
	}

	for _, c := range []struct{ fail, want string }{
		{"ResetTokenOwner", "find reset token: "},
		{"LockAccount", "lock account: "},
		{"LockResetToken", "lock reset token: "},
		{"SetPassword", "set password: "},
		{"VoidResetTokens", "void reset tokens: "},
		{"RevokeAllSessions", "revoke sessions: "},
	} {
		t.Run("redeem/"+c.fail, func(t *testing.T) {
			f := newResetFixture()
			token := f.mailedToken(t)
			f.withFailing(c.fail)
			_, err := f.svc.ResetPassword(ctx, token, "a brand new passphrase 42")
			if !errors.Is(err, errStore) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want errStore behind %q", err, c.want)
			}
		})
	}
}

// TestResetPasswordForAnAccountThatWent: a token whose account is gone by
// the time it is locked is an invalid token, and nothing is written.
func TestResetPasswordForAnAccountThatWent(t *testing.T) {
	f := newResetFixture()
	token := f.mailedToken(t)
	delete(f.store.accounts, f.user)
	if _, err := f.svc.ResetPassword(context.Background(), token, "a brand new passphrase 42"); !errors.Is(err, accounts.ErrInvalidResetToken) {
		t.Fatalf("err = %v, want ErrInvalidResetToken", err)
	}
	if len(f.store.setCalls) != 0 {
		t.Fatalf("password set %v", f.store.setCalls)
	}
}

// TestResetMailChecks: whether reset is offered follows the mailer; a
// mailer that cannot answer fails the request and the admin's link,
// named; without entropy no token is issued.
func TestResetMailChecks(t *testing.T) {
	ctx := context.Background()
	f := newResetFixture()
	if ok, err := f.svc.ResetAvailable(ctx); err != nil || !ok {
		t.Fatalf("available = %v, %v", ok, err)
	}
	f.mailer.unconfigured = true
	if ok, err := f.svc.ResetAvailable(ctx); err != nil || ok {
		t.Fatalf("available without mail = %v, %v", ok, err)
	}

	g := newResetFixture()
	g.svc = accounts.NewService(g.store, erringMailer{g.mailer}, "https://pulsix.example", func() time.Time { return *g.clock }, &cyclingReader{})
	if err := g.svc.RequestReset(ctx, "person@example.test"); !errors.Is(err, errStore) || !strings.HasPrefix(err.Error(), "check outgoing mail: ") {
		t.Fatalf("request: %v", err)
	}
	if _, err := g.svc.SendResetLink(ctx, true, uuid.Must(uuid.NewV7()), g.user); !errors.Is(err, errStore) || !strings.HasPrefix(err.Error(), "check outgoing mail: ") {
		t.Fatalf("admin link: %v", err)
	}

	h := newResetFixture()
	h.svc = accounts.NewService(h.store, h.mailer, "https://pulsix.example", func() time.Time { return *h.clock }, emptyReader{})
	if err := accounts.RequestResetNow(h.svc, ctx, "person@example.test"); err == nil || !strings.HasPrefix(err.Error(), "generate reset token: ") {
		t.Fatalf("without entropy: %v", err)
	}
	if len(h.store.tokens) != 0 || len(h.mailer.sent) != 0 {
		t.Fatal("a token or a mail without entropy")
	}
}

// TestSendResetLinkReportsWhatBecameOfTheMail: a recipient that cannot be
// read is a failed notice, logged without the link; mail settings gone
// between the check and the send are reported as not configured.
func TestSendResetLinkReportsWhatBecameOfTheMail(t *testing.T) {
	ctx := context.Background()
	actor := uuid.Must(uuid.NewV7())

	f := newResetFixture()
	f.withFailing("NoticeRecipient")
	notice, err := f.svc.SendResetLink(ctx, true, actor, f.user)
	if err != nil || notice != accounts.NoticeFailed {
		t.Fatalf("notice %q, err %v; want failed", notice, err)
	}
	if !strings.Contains(f.logs.String(), "reset link not sent") || strings.Contains(f.logs.String(), "token=") {
		t.Fatalf("log %q", f.logs.String())
	}

	g := newResetFixture()
	g.mailer.sendErr = mail.ErrNotConfigured
	notice, err = g.svc.SendResetLink(ctx, true, actor, g.user)
	if err != nil || notice != accounts.NoticeNotConfigured {
		t.Fatalf("notice %q, err %v; want not configured", notice, err)
	}
}
