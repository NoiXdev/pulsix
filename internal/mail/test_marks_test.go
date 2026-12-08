package mail_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/mail"
)

// TestTestMarksOnlyTheConversationsFailures (backlog 2.159): Test marks
// what the SMTP conversation itself returned as ErrDelivery, with the
// conversation's text unchanged, so the settings API shows the server's
// answer; a failure to load the settings is not the server's and stays
// unmarked, and "not configured" stays ErrNotConfigured.
func TestTestMarksOnlyTheConversationsFailures(t *testing.T) {
	backend := &testBackend{username: "pulsix", password: "correct horse"}
	host, port := startTestServer(t, backend, true)
	loadErr := errors.New("database gone")
	for _, tc := range []struct {
		name          string
		load          func(context.Context) (mail.SMTPSettings, error)
		delivery      bool
		notConfigured bool
	}{
		{
			name: "settings do not load",
			load: func(context.Context) (mail.SMTPSettings, error) { return mail.SMTPSettings{}, loadErr },
		},
		{
			name: "nothing stored",
			load: func(context.Context) (mail.SMTPSettings, error) {
				return mail.SMTPSettings{}, fmt.Errorf("x: %w", mail.ErrNotConfigured)
			},
			notConfigured: true,
		},
		{
			name: "server refuses the login",
			load: func(context.Context) (mail.SMTPSettings, error) {
				return mail.SMTPSettings{Host: host, Port: port, Username: "pulsix", Password: "wrong", From: "pulsix@example.test"}, nil
			},
			delivery: true,
		},
		{
			name: "server cannot be reached",
			load: func(context.Context) (mail.SMTPSettings, error) {
				return mail.SMTPSettings{Host: "127.0.0.1", Port: 1, From: "pulsix@example.test"}, nil
			},
			delivery: true,
		},
		{
			name:          "stored settings without a host",
			load:          func(context.Context) (mail.SMTPSettings, error) { return mail.SMTPSettings{}, nil },
			delivery:      true,
			notConfigured: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := mail.NewSMTP(tc.load).Test(context.Background(), "dest@example.test")
			if err == nil {
				t.Fatal("Test succeeded, want an error")
			}
			if got := errors.Is(err, mail.ErrDelivery); got != tc.delivery {
				t.Errorf("errors.Is(%v, ErrDelivery) = %v, want %v", err, got, tc.delivery)
			}
			if got := errors.Is(err, mail.ErrNotConfigured); got != tc.notConfigured {
				t.Errorf("errors.Is(%v, ErrNotConfigured) = %v, want %v", err, got, tc.notConfigured)
			}
			if strings.Contains(err.Error(), mail.ErrDelivery.Error()) {
				t.Errorf("error text %q carries the mark; the server's text must stay as it is", err)
			}
			if !tc.delivery && !tc.notConfigured && !errors.Is(err, loadErr) {
				t.Errorf("Test = %v, want the loader's error passed on", err)
			}
		})
	}
}

// TestTestSendsTheTestMessage: a server that takes the message is no
// error at all, and receives the test message.
func TestTestSendsTheTestMessage(t *testing.T) {
	backend := &testBackend{username: "pulsix", password: "correct horse"}
	host, port := startTestServer(t, backend, true)
	m := mail.NewSMTP(func(context.Context) (mail.SMTPSettings, error) {
		return mail.SMTPSettings{Host: host, Port: port, Username: "pulsix", Password: "correct horse", From: "pulsix@example.test"}, nil
	})
	if err := m.Test(context.Background(), "dest@example.test"); err != nil {
		t.Fatalf("Test = %v, want nil", err)
	}
	if got := backend.recorded(); len(got) != 1 || !strings.Contains(string(got[0].data), "Pulsix test e-mail") {
		t.Fatalf("recorded = %+v, want the one test message", got)
	}
}

// TestTestPassesOnAPasswordThatDoesNotOpen (backlog 2.159 fix round 1): a
// loader that reports a stored password that does not open with the
// master key (ErrPasswordDoesNotOpen) reaches Test's caller as that, and
// not as the server's failure, so the settings API can name the cause.
func TestTestPassesOnAPasswordThatDoesNotOpen(t *testing.T) {
	m := mail.NewSMTP(func(context.Context) (mail.SMTPSettings, error) {
		return mail.SMTPSettings{}, fmt.Errorf("open smtp password: %w: %w", mail.ErrPasswordDoesNotOpen, errors.New("cipher: message authentication failed"))
	})
	err := m.Test(context.Background(), "dest@example.test")
	if !errors.Is(err, mail.ErrPasswordDoesNotOpen) || errors.Is(err, mail.ErrDelivery) {
		t.Fatalf("Test = %v, want ErrPasswordDoesNotOpen and not ErrDelivery", err)
	}
}
