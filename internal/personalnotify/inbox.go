package personalnotify

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/notifyprefs"
)

// ErrNotFound: the organization is not the person's, or the item is not
// theirs.
var ErrNotFound = errors.New("not found")

// UnreadCount is the unread top-level items of one event in one
// organization.
type UnreadCount struct {
	OrgID uuid.UUID
	Event notifyprefs.Event
	Count int
}

// InboxStore is the inbox's storage (SQLStore, notifyprefs.SQLStore for
// the memberships).
type InboxStore interface {
	Memberships(ctx context.Context, user uuid.UUID) ([]notifyprefs.Membership, error)
	// ListItems is the person's top-level items in org, of the given
	// events, newest activity first, summaries with their newest children.
	ListItems(ctx context.Context, user, org uuid.UUID, events []notifyprefs.Event, limit int) ([]Item, error)
	UnreadCounts(ctx context.Context, user uuid.UUID) ([]UnreadCount, error)
	// MarkRead marks the item (and a summary's children) read; found is
	// false when the person has no such item.
	MarkRead(ctx context.Context, user, id uuid.UUID, now time.Time) (found bool, err error)
	MarkAllRead(ctx context.Context, user, org uuid.UUID, now time.Time) error
}

// Inbox reads and marks a person's in-app items.
type Inbox struct {
	store InboxStore
	now   func() time.Time
}

// NewInbox wires the inbox; a nil now is time.Now.
func NewInbox(store InboxStore, now func() time.Time) *Inbox {
	if now == nil {
		now = time.Now
	}
	return &Inbox{store: store, now: now}
}

// OrgUnread is another organization with unread items (the bell's marker).
type OrgUnread struct {
	Slug, Name string
	Count      int
}

// Counts is the bell's badge: the current organization's unread items and
// the other organizations that have some (plan R13).
type Counts struct {
	Unread int
	Others []OrgUnread
}

// Page is the bell's list with its counts.
type Page struct {
	Items []Item
	Counts
}

// List is the person's items in the organization named by slug, only the
// events the person's role there still allows (plan R11).
func (b *Inbox) List(ctx context.Context, user uuid.UUID, slug string, limit int) (Page, error) {
	ms, cur, err := b.membership(ctx, user, slug)
	if err != nil {
		return Page{}, err
	}
	if limit <= 0 || limit > MaxList {
		limit = MaxList
	}
	items, err := b.store.ListItems(ctx, user, cur.OrgID, allowedEvents(cur), limit)
	if err != nil {
		return Page{}, fmt.Errorf("list notifications: %w", err)
	}
	counts, err := b.counts(ctx, user, ms, cur)
	if err != nil {
		return Page{}, err
	}
	return Page{Items: items, Counts: counts}, nil
}

// Unread is the bell's badge for the organization named by slug.
func (b *Inbox) Unread(ctx context.Context, user uuid.UUID, slug string) (Counts, error) {
	ms, cur, err := b.membership(ctx, user, slug)
	if err != nil {
		return Counts{}, err
	}
	return b.counts(ctx, user, ms, cur)
}

// MarkRead marks one of the person's items read (opening it).
func (b *Inbox) MarkRead(ctx context.Context, user, id uuid.UUID) error {
	found, err := b.store.MarkRead(ctx, user, id, b.now())
	if err != nil {
		return fmt.Errorf("mark notification read: %w", err)
	}
	if !found {
		return ErrNotFound
	}
	return nil
}

// MarkAllRead marks every item of the organization named by slug read.
func (b *Inbox) MarkAllRead(ctx context.Context, user uuid.UUID, slug string) error {
	_, cur, err := b.membership(ctx, user, slug)
	if err != nil {
		return err
	}
	if err := b.store.MarkAllRead(ctx, user, cur.OrgID, b.now()); err != nil {
		return fmt.Errorf("mark notifications read: %w", err)
	}
	return nil
}

func (b *Inbox) membership(ctx context.Context, user uuid.UUID, slug string) ([]notifyprefs.Membership, notifyprefs.Membership, error) {
	ms, err := b.store.Memberships(ctx, user)
	if err != nil {
		return nil, notifyprefs.Membership{}, fmt.Errorf("read memberships: %w", err)
	}
	for _, m := range ms {
		if m.Slug == slug {
			return ms, m, nil
		}
	}
	return nil, notifyprefs.Membership{}, ErrNotFound
}

func (b *Inbox) counts(ctx context.Context, user uuid.UUID, ms []notifyprefs.Membership, cur notifyprefs.Membership) (Counts, error) {
	rows, err := b.store.UnreadCounts(ctx, user)
	if err != nil {
		return Counts{}, fmt.Errorf("count notifications: %w", err)
	}
	byOrg := map[uuid.UUID]int{}
	for _, r := range rows {
		for _, m := range ms {
			if m.OrgID == r.OrgID && m.Allows(r.Event) {
				byOrg[r.OrgID] += r.Count
			}
		}
	}
	out := Counts{Unread: byOrg[cur.OrgID], Others: []OrgUnread{}}
	for _, m := range ms {
		if m.OrgID != cur.OrgID && byOrg[m.OrgID] > 0 {
			out.Others = append(out.Others, OrgUnread{Slug: m.Slug, Name: m.Name, Count: byOrg[m.OrgID]})
		}
	}
	return out, nil
}

func allowedEvents(m notifyprefs.Membership) []notifyprefs.Event {
	var out []notifyprefs.Event
	for _, e := range notifyprefs.Events() {
		if m.Allows(e) {
			out = append(out, e)
		}
	}
	return out
}
