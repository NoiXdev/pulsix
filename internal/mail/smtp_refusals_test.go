package mail_test

import (
	"context"
	"errors"
	"io"
	"net/textproto"
	"strings"
	"testing"

	gosmtp "github.com/emersion/go-smtp"

	"github.com/noixdev/pulsix/internal/mail"
)

// refusingBackend refuses a named sender at MAIL FROM and a named
// recipient's message after its data, the two refusals a server gives
// besides an unknown mailbox.
type refusingBackend struct {
	inner                  *testBackend
	refuseFrom, refuseData string
}

func (b *refusingBackend) NewSession(_ *gosmtp.Conn) (gosmtp.Session, error) {
	return &refusingSession{testSession: testSession{backend: b.inner}, b: b}, nil
}

type refusingSession struct {
	testSession
	b *refusingBackend
}

func (s *refusingSession) Mail(from string, o *gosmtp.MailOptions) error {
	if from == s.b.refuseFrom {
		return &gosmtp.SMTPError{Code: 553, EnhancedCode: gosmtp.EnhancedCode{5, 7, 1}, Message: "sender refused"}
	}
	return s.testSession.Mail(from, o)
}

func (s *refusingSession) Data(r io.Reader) error {
	if len(s.to) == 1 && s.to[0] == s.b.refuseData {
		_, _ = io.Copy(io.Discard, r)
		return &gosmtp.SMTPError{Code: 554, EnhancedCode: gosmtp.EnhancedCode{5, 6, 0}, Message: "content refused"}
	}
	return s.testSession.Data(r)
}

func refusingMailer(t *testing.T, b *refusingBackend, from string) *mail.SMTP {
	t.Helper()
	host, port := startTestServer(t, b, true)
	return mail.NewSMTP(func(context.Context) (mail.SMTPSettings, error) {
		return mail.SMTPSettings{Host: host, Port: port, From: from}, nil
	})
}

// TestSendReportsWhoStillNeedsTheMessage: a refused sender fails every
// recipient, a message refused after its data fails only that recipient;
// the error says how many are owed and unwraps to the server's refusal.
func TestSendReportsWhoStillNeedsTheMessage(t *testing.T) {
	t.Run("sender refused", func(t *testing.T) {
		inner := &testBackend{}
		m := refusingMailer(t, &refusingBackend{inner: inner, refuseFrom: "blocked@example.test"}, "blocked@example.test")
		err := m.SendMany(context.Background(), []string{"a@example.test", "b@example.test"}, "s", "b")
		var partial *mail.PartialError
		if !errors.As(err, &partial) || len(partial.Failed) != 2 {
			t.Fatalf("err = %v, want both recipients owed", err)
		}
		if !strings.HasPrefix(err.Error(), "send to 2 of the recipients failed: mail from: ") {
			t.Fatalf("message %q", err.Error())
		}
		var protoErr *textproto.Error
		if !errors.As(err, &protoErr) || protoErr.Code != 553 {
			t.Fatalf("the refusal does not unwrap to the server's 553: %v", err)
		}
		if len(inner.recorded()) != 0 {
			t.Fatal("a message was accepted")
		}
	})
	t.Run("message refused after its data", func(t *testing.T) {
		inner := &testBackend{}
		m := refusingMailer(t, &refusingBackend{inner: inner, refuseData: "spam-filtered@example.test"}, "pulsix@example.test")
		err := m.SendMany(context.Background(), []string{"spam-filtered@example.test", "ops@example.test"}, "s", "b")
		var partial *mail.PartialError
		if !errors.As(err, &partial) || len(partial.Failed) != 1 || partial.Failed[0] != "spam-filtered@example.test" {
			t.Fatalf("err = %v, want only the refused recipient owed", err)
		}
		if !strings.Contains(err.Error(), "close message: ") {
			t.Fatalf("message %q does not name the step", err.Error())
		}
		if got := inner.recorded(); len(got) != 1 || got[0].to[0] != "ops@example.test" {
			t.Fatalf("delivered %+v, want ops only", got)
		}
	})
}

// TestSendWithHeadersCarriesTheFields: the extra fields travel in the
// message's header block.
func TestSendWithHeadersCarriesTheFields(t *testing.T) {
	inner := &testBackend{}
	m := refusingMailer(t, &refusingBackend{inner: inner}, "pulsix@example.test")
	if err := m.SendWithHeaders(context.Background(), "ops@example.test", "s", "body", []mail.Header{{Name: "List-Unsubscribe", Value: "<https://pulsix.example/u>"}}); err != nil {
		t.Fatal(err)
	}
	got := inner.recorded()
	if len(got) != 1 || !strings.Contains(string(got[0].data), "List-Unsubscribe: <https://pulsix.example/u>\r\n") {
		t.Fatalf("delivered %+v", got)
	}
}

// TestSendWithHeadersPropagatesSettingsLoaderError: settings that cannot
// be loaded fail the send, named.
func TestSendWithHeadersPropagatesSettingsLoaderError(t *testing.T) {
	m := mail.NewSMTP(func(context.Context) (mail.SMTPSettings, error) {
		return mail.SMTPSettings{}, errors.New("vault sealed")
	})
	err := m.SendWithHeaders(context.Background(), "ops@example.test", "s", "b", nil)
	if err == nil || !strings.HasPrefix(err.Error(), "load smtp settings: ") {
		t.Fatalf("err = %v", err)
	}
}
