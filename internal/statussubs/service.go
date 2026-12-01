// Package statussubs holds the visitor e-mail subscriptions of status
// pages (backlog 5.8; spec docs/superpowers/specs/2026-12-01-status-pages-
// design.md, "5C-3"; plan docs/superpowers/plans/2026-12-01-status-pages-
// 5C-3-subscriptions.md): the page's switch, the double opt-in, the
// one-click unsubscribe, the round that turns incident updates and
// maintenance announcements into mails, and the dispatcher that sends them.
//
// Subscriber addresses are personal data. They leave the database only to
// the SMTP conversation and to the page's operators: never into a log
// line, an error text, an audit entry or a public answer.
package statussubs

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/statuspages"
)

// Sentinel errors the transports map.
var (
	ErrNotFound       = errors.New("not found")
	ErrInvalidInput   = errors.New("invalid input")
	ErrInvalidAddress = errors.New("not an e-mail address subscriptions can be sent to")
	// ErrUnavailable is turning subscriptions on while the installation
	// cannot send them (plan R9); errors.As finds *UnavailableError.
	ErrUnavailable = errors.New("subscriptions are not available on this installation")
)

// Reasons subscriptions are unavailable (plan R9).
const (
	ReasonMailNotConfigured = "mail_not_configured"
	ReasonNoAddress         = "no_address"
)

// UnavailableError says why subscriptions cannot be turned on.
type UnavailableError struct{ Reason string }

func (e *UnavailableError) Error() string { return ErrUnavailable.Error() + " (" + e.Reason + ")" }

// Unwrap makes errors.Is(err, ErrUnavailable) hold.
func (e *UnavailableError) Unwrap() error { return ErrUnavailable }

// Timing (plan R4, R10-R12).
const (
	// ConfirmValidity is how long a confirmation link works and a pending
	// address is kept.
	ConfirmValidity = 48 * time.Hour
	// ConfirmResend is the least time between two confirmation mails to
	// one pending address.
	ConfirmResend = 10 * time.Minute
	// BurstWindow is how long an incident's or window's first event waits
	// for more before its mail goes out.
	BurstWindow = 60 * time.Second
	// StartGrace is how late a stretch's start may be seen and still be
	// mailed as started.
	StartGrace = 10 * time.Minute
	// MaxListed is the most subscribers the admin list shows.
	MaxListed = 1000
	// MaxPrivacyURL is the longest privacy link.
	MaxPrivacyURL = 500
)

// MailCheck says whether the installation can send mail; *mail.SMTP
// satisfies it.
type MailCheck interface {
	Configured(ctx context.Context) (bool, error)
}

// Deps wires Service.
type Deps struct {
	Store Store
	Keys  Keys
	Mail  MailCheck
	// Addresses are the status pages' addresses; links in mails need one.
	Addresses statuspages.Addresses
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// Rand is the entropy of ids and nonces; nil is crypto/rand.
	Rand io.Reader
}

// Service manages subscriptions.
type Service struct{ d Deps }

// NewService wires the service.
func NewService(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Rand == nil {
		d.Rand = rand.Reader
	}
	return &Service{d: d}
}

// stamp is now as Postgres keeps it (microseconds).
func (s *Service) stamp() time.Time { return s.d.Now().UTC().Truncate(time.Microsecond) }

func (s *Service) newID() uuid.UUID {
	id, err := uuid.NewV7FromReader(s.d.Rand)
	if err != nil {
		panic(err) //nolint:forbidigo // entropy failure is unrecoverable, like uuid.Must
	}
	return id
}

func (s *Service) nonce() []byte {
	b := make([]byte, 16)
	if _, err := io.ReadFull(s.d.Rand, b); err != nil {
		panic(err) //nolint:forbidigo // entropy failure is unrecoverable, like uuid.Must
	}
	return b
}

// Available says whether subscriptions can be turned on, and if not, why
// (plan R9).
func (s *Service) Available(ctx context.Context) (bool, string, error) {
	if !s.d.Addresses.Status().Available {
		return false, ReasonNoAddress, nil
	}
	ok, err := s.d.Mail.Configured(ctx)
	if err != nil {
		return false, "", err
	}
	if !ok {
		return false, ReasonMailNotConfigured, nil
	}
	return true, "", nil
}
