package statussubs

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// Store is the service's database port. The admin side is called scoped
// to the page's organization; SubscribablePage and the token look-ups read
// across organizations.
type Store interface {
	InTx(ctx context.Context, orgID uuid.UUID, fn func(ctx context.Context) error) error

	// Page reads the page's switch; ErrNotFound for a page the
	// organization does not have.
	Page(ctx context.Context, orgID, pageID uuid.UUID) (PageInfo, error)
	SetSettings(ctx context.Context, orgID, pageID uuid.UUID, enabled bool, privacyURL string) error
	Counts(ctx context.Context, orgID, pageID uuid.UUID) (confirmed, pending int, err error)
	List(ctx context.Context, orgID, pageID uuid.UUID, limit int) ([]Subscriber, error)
	// Remove deletes a subscriber of the page; ErrNotFound without one.
	Remove(ctx context.Context, orgID, pageID, id uuid.UUID) error

	// SubscribablePage finds the published page with the switch on that t
	// names; ErrNotFound for any other.
	SubscribablePage(ctx context.Context, t Target) (orgID, pageID uuid.UUID, err error)
	// LockSubscriber reads and locks the page's subscriber with the
	// address (case ignored); ErrNotFound without one.
	LockSubscriber(ctx context.Context, orgID, pageID uuid.UUID, email string) (SubscriberState, error)
	// InsertSubscriber adds a pending subscriber; false when a concurrent
	// request added the address first.
	InsertSubscriber(ctx context.Context, n NewSubscriber) (bool, error)
	// RenewSubscriber gives a pending subscriber a new confirmation link.
	RenewSubscriber(ctx context.Context, orgID, id uuid.UUID, nonce, confirmHash []byte, now, expires time.Time) error
	// QueueConfirmMail drops the subscriber's pending confirmation mails,
	// unsent or waiting for a retry, and queues one, due now.
	QueueConfirmMail(ctx context.Context, orgID, subscriberID, mailID uuid.UUID) error
	// FindByConfirmHash finds a confirmation link's subscriber;
	// ErrNotFound without one.
	FindByConfirmHash(ctx context.Context, hash []byte) (ConfirmRow, error)
	// Confirm confirms the pending subscriber whose link hash still is
	// hash and has not expired by now; false otherwise.
	Confirm(ctx context.Context, id uuid.UUID, hash []byte, now time.Time) (bool, error)
	// FindByUnsubscribeHash finds an unsubscribe link's subscriber;
	// ErrNotFound without one.
	FindByUnsubscribeHash(ctx context.Context, hash []byte) (id uuid.UUID, stored []byte, err error)
	DeleteSubscriber(ctx context.Context, id uuid.UUID) error
}

// PageInfo is a page as the subscription settings see it.
type PageInfo struct {
	ID         uuid.UUID
	Name, Slug string
	Published  bool
	Enabled    bool
	PrivacyURL string
}

// Settings are a page's subscription settings with its counts (plan R14).
type Settings struct {
	Enabled    bool
	PrivacyURL string
	// Available says whether the installation can send them, Reason why
	// not (ReasonMailNotConfigured, ReasonNoAddress).
	Available bool
	Reason    string
	Confirmed int
	Pending   int
}

// Subscriber is one subscribed address, for the page's operators only.
type Subscriber struct {
	ID          uuid.UUID
	Email       string
	CreatedAt   time.Time
	ConfirmedAt *time.Time
}

// State is "confirmed" or "pending".
func (s Subscriber) State() string {
	if s.ConfirmedAt != nil {
		return "confirmed"
	}
	return "pending"
}

// Target names the page a visitor subscribes on: by its slug, or by the
// verified custom domain serving PageID.
type Target struct {
	Slug   string
	Domain string
	PageID uuid.UUID
}

// SubscriberState is what Subscribe needs of an existing subscriber.
type SubscriberState struct {
	ID            uuid.UUID
	ConfirmedAt   *time.Time
	ConfirmSentAt time.Time
}

// NewSubscriber is a pending subscriber to insert.
type NewSubscriber struct {
	OrgID, PageID, ID uuid.UUID
	Email             string
	Nonce             []byte
	ConfirmHash       []byte
	UnsubscribeHash   []byte
	Now, Expires      time.Time
}

// ConfirmRow is a confirmation link's subscriber.
type ConfirmRow struct {
	ID        uuid.UUID
	Hash      []byte
	ExpiresAt *time.Time
	PageName  string
}
