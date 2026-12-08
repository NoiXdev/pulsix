// Package mail sends transactional e-mail over SMTP, configured through
// instance settings rather than the environment: internal/setup persists
// the settings (sealed) and hands this package a loader function so every
// Send/Test call sees whatever is currently stored, without a restart.
package mail

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// sessionTimeout bounds one whole SMTP conversation, from the dial to
// QUIT, unless the caller's context ends it sooner. Without it a server
// that accepts the connection and never answers would hold the caller —
// an invitation request or a notification dispatcher — forever.
const sessionTimeout = 30 * time.Second

// sessionDeadline is when the whole SMTP conversation must be over: the
// caller's own deadline when it is the nearer one, otherwise now plus
// sessionTimeout. Pulled out of deliver so both branches are testable
// without waiting out a real 30-second session or making the constant
// injectable for the tests' sake alone (backlog 2.79).
func sessionDeadline(ctx context.Context, now time.Time) time.Time {
	deadline := now.Add(sessionTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		return d
	}
	return deadline
}

// ErrNotConfigured means the instance has no outbound mail settings at all.
// It is a state, not a delivery failure: callers that can do without mail
// (an invitation, whose link the administrator can hand over instead) tell
// it apart from a server that rejected or could not take the message. A
// settings loader passed to NewSMTP reports "nothing stored" by returning an
// error that wraps it.
var ErrNotConfigured = errors.New("smtp is not configured")

// ErrPasswordDoesNotOpen means the stored SMTP password does not open with
// this instance's master key (settings restored under another key, for
// example). Like ErrNotConfigured, a settings loader passed to NewSMTP
// reports it by returning an error that wraps it. It is the admin's to fix
// by saving the password again, so the settings API names it; it is not
// the SMTP server's failure, and not a database failure either (backlog
// 2.159).
var ErrPasswordDoesNotOpen = errors.New("the stored SMTP password does not open with this master key")

// ErrDelivery marks what Test got from the SMTP conversation itself (the
// server could not be reached, refused the login, the sender or a
// recipient, or the message), as opposed to a failure to load the stored
// settings, which is the manager's. The mark does not change the error's
// text: the settings API shows the server's answer as it is (backlog
// 2.159).
var ErrDelivery = errors.New("smtp delivery failed")

// deliveryError marks err as ErrDelivery, keeping its text.
type deliveryError struct{ err error }

func (e deliveryError) Error() string   { return e.err.Error() }
func (e deliveryError) Unwrap() []error { return []error{ErrDelivery, e.err} }

// errHeaderInjection is returned when an address that goes into a header
// line carries a line break.
var errHeaderInjection = errors.New("smtp: address contains a line break")

// SMTPSettings is the outbound mail configuration an instance administrator
// provides through the settings API. Password is held in the clear only in
// memory — internal/setup seals it with the instance master key before it
// is ever persisted, and unseals it only to build one of these.
type SMTPSettings struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
	StartTLS bool
}

// SMTP sends mail via net/smtp, using whatever SMTPSettings its loader
// currently reports. It implements tenancy.Mailer.
type SMTP struct {
	load func(ctx context.Context) (SMTPSettings, error)
}

// NewSMTP builds a Mailer that resolves its settings on every call through
// load — normally a *setup.Service's LoadSMTP method — so a settings change
// takes effect immediately, with no need to rebuild this value or restart
// the process.
func NewSMTP(load func(ctx context.Context) (SMTPSettings, error)) *SMTP {
	return &SMTP{load: load}
}

// Send implements tenancy.Mailer: it loads the current settings and
// delivers one message. It returns an error wrapping ErrNotConfigured when
// no settings exist.
func (m *SMTP) Send(ctx context.Context, to, subject, body string) error {
	settings, err := m.load(ctx)
	if err != nil {
		return fmt.Errorf("load smtp settings: %w", err)
	}
	return deliver(ctx, settings, []string{to}, subject, body, nil)
}

// Header is one extra header field of a message, such as a list mail's
// List-Unsubscribe (status page subscriptions, plan 5C-3 R13).
type Header struct {
	Name, Value string
}

// SendWithHeaders is Send with extra header fields. A name outside the
// field-name characters, or a value with a line break or another control
// character, is refused before anything is dialled.
func (m *SMTP) SendWithHeaders(ctx context.Context, to, subject, body string, headers []Header) error {
	if err := checkHeaders(headers); err != nil {
		return err
	}
	settings, err := m.load(ctx)
	if err != nil {
		return fmt.Errorf("load smtp settings: %w", err)
	}
	return deliver(ctx, settings, []string{to}, subject, body, headers)
}

// checkHeaders refuses what could end a header line or start another.
func checkHeaders(headers []Header) error {
	for _, h := range headers {
		if h.Name == "" {
			return errHeaderInjection
		}
		for _, c := range []byte(h.Name) {
			if !fieldNameByte(c) {
				return errHeaderInjection
			}
		}
		for _, c := range []byte(h.Value) {
			if c < 0x20 || c == 0x7f {
				return errHeaderInjection
			}
		}
	}
	return nil
}

// fieldNameByte reports whether c may appear in a header field name as
// this package writes them: letters, digits and hyphens.
func fieldNameByte(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-'
}

// SendMany delivers one message to several recipients in one SMTP
// conversation (every address is a RCPT TO and listed in the To header).
// A notification channel's recipients share the message, the way a
// mailing list does.
func (m *SMTP) SendMany(ctx context.Context, to []string, subject, body string) error {
	if len(to) == 0 {
		return errors.New("smtp: no recipients")
	}
	settings, err := m.load(ctx)
	if err != nil {
		return fmt.Errorf("load smtp settings: %w", err)
	}
	return deliver(ctx, settings, to, subject, body, nil)
}

// Configured reports whether the instance has outbound mail settings. A
// loader error other than "nothing stored" is returned as is.
func (m *SMTP) Configured(ctx context.Context) (bool, error) {
	settings, err := m.load(ctx)
	if errors.Is(err, ErrNotConfigured) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("load smtp settings: %w", err)
	}
	return settings.Host != "", nil
}

// Test sends a fixed test message to to, using the currently stored
// settings, and returns whatever error the SMTP conversation actually
// produced (dial failure, authentication rejection, a 5xx from the
// server, ...) so the settings UI can show the server's real response
// rather than a generic failure. What the conversation returns is marked
// ErrDelivery; a failure to load the settings is not.
func (m *SMTP) Test(ctx context.Context, to string) error {
	settings, err := m.load(ctx)
	if err != nil {
		return fmt.Errorf("load smtp settings: %w", err)
	}
	if err := deliver(ctx, settings, []string{to}, "Pulsix test e-mail", "This is a test message sent from your Pulsix instance's SMTP settings.", nil); err != nil {
		return deliveryError{err: err}
	}
	return nil
}

// Discard is a Mailer that accepts and drops every message. It exists for
// tests and for any environment that deliberately runs without outbound
// mail configured.
type Discard struct{}

// Send always succeeds and sends nothing.
func (Discard) Send(context.Context, string, string, string) error { return nil }

// deliver opens one SMTP conversation, bounded by sessionTimeout or ctx's
// deadline, and sends a single message to every recipient. It is
// deliberately not net/smtp's own SendMail: that function decides on its
// own, from what the server advertises, whether to use STARTTLS, giving the
// caller no way to either insist on it or refuse it. Here StartTLS is an
// explicit setting: when true and the server does not offer the extension,
// this fails loudly instead of silently sending in the clear; when false,
// no TLS is attempted at all, matching a test server that offers none.
// InsecureSkipVerify is never set — the certificate is always verified
// against settings.Host.
func deliver(ctx context.Context, settings SMTPSettings, to []string, subject, body string, headers []Header) (err error) {
	// The AfterFunc below ends a blocked read by pushing the connection's
	// deadline to now, which surfaces as a plain "i/o timeout" with
	// nothing left to say the cause was the caller going away. Carry the
	// context's own error alongside the transport one so errors.Is finds
	// it, and a dispatcher can tell "we are shutting down" apart from
	// "the mail server failed" (backlog 2.79). ctx.Err() is the CALLER's
	// cancellation or deadline only — sessionTimeout lives on dctx, so a
	// session that simply ran long still reports as the timeout it is.
	defer func() {
		if err != nil && ctx.Err() != nil {
			err = fmt.Errorf("%w (%w)", err, ctx.Err())
		}
	}()
	if settings.Host == "" {
		return ErrNotConfigured
	}
	if strings.ContainsAny(settings.From, "\r\n") {
		return errHeaderInjection
	}
	if err := checkHeaders(headers); err != nil {
		return err
	}
	for _, rcpt := range to {
		if strings.ContainsAny(rcpt, "\r\n") {
			return errHeaderInjection
		}
	}
	deadline := sessionDeadline(ctx, time.Now())
	dctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	addr := net.JoinHostPort(settings.Host, strconv.Itoa(settings.Port))
	conn, err := (&net.Dialer{}).DialContext(dctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("dial %s: %w", addr, err)
	}
	// Every later read and write of the conversation shares the deadline.
	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return fmt.Errorf("set smtp deadline: %w", err)
	}
	// dctx.Done fires at the deadline above, or the moment ctx itself is
	// cancelled — a caller disconnecting or shutting down should not have
	// to wait out the rest of sessionTimeout for a conn read to notice.
	stop := context.AfterFunc(dctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()
	c, err := smtp.NewClient(conn, settings.Host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("smtp greeting from %s: %w", addr, err)
	}
	defer c.Close() //nolint:errcheck

	if settings.StartTLS {
		ok, _ := c.Extension("STARTTLS")
		if !ok {
			return errors.New("smtp: server does not support STARTTLS")
		}
		if err := c.StartTLS(&tls.Config{ServerName: settings.Host}); err != nil {
			return fmt.Errorf("starttls: %w", err)
		}
	}

	if settings.Username != "" {
		ok, _ := c.Extension("AUTH")
		if !ok {
			// An operator who configured a username expects it to actually
			// be used. Silently falling through to an unauthenticated
			// conversation would either have the server reject the message
			// anyway (masking the real problem as a Mail/Rcpt/Data error)
			// or, worse, have it accept mail the operator believed required
			// a credential — fail loudly here instead.
			return errors.New("smtp: server does not support AUTH but credentials were provided")
		}
		auth := smtp.PlainAuth("", settings.Username, settings.Password, settings.Host)
		if err := c.Auth(auth); err != nil {
			return fmt.Errorf("authenticate: %w", err)
		}
	}

	// One transaction per recipient, all in this one session (backlog
	// 2.74). A single transaction addressed to the whole list puts every
	// address in the To: header of a message all of them receive, so each
	// learns who else is on the channel — for an alerting channel that is
	// the on-call roster, and often customers' addresses. Asking to be
	// notified is not agreeing to have your address published to everyone
	// else who did.
	//
	// Per-recipient also makes a partial outcome expressible: one refused
	// mailbox no longer costs the recipients the server accepted, and the
	// error below names exactly who is left so a retry can be aimed.
	// Reusing the connection keeps the cost one session, not one per
	// address.
	var failed []string
	var firstErr error
	for _, rcpt := range to {
		if err := deliverOne(c, settings.From, rcpt, subject, body, headers); err != nil {
			failed = append(failed, rcpt)
			if firstErr == nil {
				firstErr = err
			}
			// A session-level failure (the connection died, the server is
			// shutting down) will fail identically for everyone left, so
			// stop and report the rest as unsent rather than hammering a
			// dead socket for each one.
			if dctx.Err() != nil {
				failed = append(failed, remaining(to, rcpt)...)
				break
			}
			continue
		}
	}
	if firstErr != nil {
		_ = c.Quit()
		return &PartialError{Failed: failed, Err: firstErr}
	}
	// The server accepted every message here: each w.Close sent the final
	// dot and read the reply, so a nil error means they are queued and out
	// of our hands.
	//
	// Everything after this point is therefore no longer about delivery.
	// QUIT is a courtesy, and servers routinely skip the 221 — a reset, an
	// idle reaper, a proxy closing a pooled socket the moment the message
	// is handed on. Returning that as a send failure makes callers undo
	// work that did happen: the invitation is deleted while its mail is
	// already travelling, and the recipient is left holding a link to
	// something that no longer exists (backlog 1.25). The deferred Close
	// releases the connection either way.
	_ = c.Quit()
	return nil
}

// deliverOne runs one MAIL/RCPT/DATA transaction on an open session. The
// message names only this recipient, which is the whole point of the
// per-recipient loop above.
func deliverOne(c *smtp.Client, from, rcpt, subject, body string, headers []Header) error {
	if err := c.Mail(from); err != nil {
		return fmt.Errorf("mail from: %w", err)
	}
	if err := c.Rcpt(rcpt); err != nil {
		// Leave the transaction open-but-abandoned: the next Mail call
		// starts a fresh one, and a server that cares resets on it.
		return fmt.Errorf("rcpt to: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("data: %w", err)
	}
	if _, err := w.Write(buildMessage(from, []string{rcpt}, subject, body, headers...)); err != nil {
		_ = w.Close()
		return fmt.Errorf("write message: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("close message: %w", err)
	}
	return nil
}

// remaining returns the recipients after cur in to — those a session-level
// failure means were never attempted.
func remaining(to []string, cur string) []string {
	for i, r := range to {
		if r == cur {
			return to[i+1:]
		}
	}
	return nil
}

// PartialError reports that a send reached some recipients and not
// others. Failed names the ones still owed the message, so a caller
// retrying does not resend to everybody — which, before per-recipient
// delivery, is what one refused mailbox caused on every attempt until the
// delivery gave up (backlog 2.74). A send that reached nobody is also a
// PartialError, with every recipient in Failed: the caller's question is
// always "who still needs this", and answering it one way keeps that
// caller free of a special case.
type PartialError struct {
	Failed []string
	Err    error
}

func (e *PartialError) Error() string {
	return fmt.Sprintf("send to %d of the recipients failed: %v", len(e.Failed), e.Err)
}

func (e *PartialError) Unwrap() error { return e.Err }

// buildMessage renders a minimal RFC 5322 plain-text message in UTF-8.
//
// The subject is the one header built from data a user controls (an
// organization's name goes into every invitation's subject), so it is
// encoded defensively rather than trusted: any line break is folded into a
// space first — a CR or LF there would otherwise end the header and let the
// rest of the value inject headers of its own — and the result is written
// as an RFC 2047 encoded word whenever it is not plain printable ASCII,
// which also carries non-ASCII names correctly. Organization names are
// additionally refused control characters at validation
// (tenancy.ValidateOrgName); this is the second line of defence. The
// addresses are checked for line breaks by deliver before this runs.
//
// headers, checked by checkHeaders, follow the Subject line as given.
func buildMessage(from string, to []string, subject, body string, headers ...Header) []byte {
	subject = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ").Replace(subject)
	var b strings.Builder
	b.WriteString("From: " + from + "\r\n")
	b.WriteString(foldAddressHeader("To", to))
	b.WriteString("Subject: " + mime.QEncoding.Encode("utf-8", subject) + "\r\n")
	for _, h := range headers {
		b.WriteString(h.Name + ": " + h.Value + "\r\n")
	}
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("Content-Transfer-Encoding: 8bit\r\n")
	b.WriteString("\r\n")
	b.WriteString(body)
	b.WriteString("\r\n")
	return []byte(b.String())
}

// maxHeaderLine is RFC 5322 §2.1.1's hard limit: a line, excluding its
// CRLF, must not exceed 998 characters. A channel with enough recipients
// used to produce a To: header well past it on one unfolded line, which a
// strict server may reject outright and a lenient one may truncate —
// silently dropping recipients from a notification (backlog 2.79).
const maxHeaderLine = 998

// foldAddressHeader renders an address list as a folded header field,
// returning it with its trailing CRLF. Folding is RFC 5322 §2.2.3: a
// continuation line begins with whitespace, and the receiver unfolds it
// back into one logical field. Each line is kept under maxHeaderLine; a
// single address longer than that is still emitted whole on its own line
// rather than split, because splitting inside an address would corrupt
// it — too long and intact beats short and wrong.
func foldAddressHeader(name string, addrs []string) string {
	if len(addrs) == 0 {
		return name + ": \r\n"
	}
	var b strings.Builder
	line := name + ":"
	for i, a := range addrs {
		piece := " " + a
		if i < len(addrs)-1 {
			piece += ","
		}
		// Fold before this address when adding it would pass the limit,
		// never on the first one of a line (which would loop forever on
		// an over-long single address).
		if line != name+":" && len(line)+len(piece) > maxHeaderLine {
			b.WriteString(line + "\r\n")
			line = ""
		}
		line += piece
	}
	b.WriteString(line + "\r\n")
	return b.String()
}
