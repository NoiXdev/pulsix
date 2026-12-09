package personalnotify

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/notifyprefs"
)

// SQLStore implements InboxStore and the notifier's storage on the shared
// *db.DB. The inbox runs unscoped and keys every statement by the person
// (plan R3); the notifier's statements run in its organization's
// transaction.
type SQLStore struct {
	d     *db.DB
	q     *gen.Queries
	prefs *notifyprefs.SQLStore
}

// NewSQLStore builds the store on d.
func NewSQLStore(d *db.DB) *SQLStore {
	return &SQLStore{d: d, q: gen.New(d), prefs: notifyprefs.NewSQLStore(d)}
}

// Memberships implements InboxStore.
func (s *SQLStore) Memberships(ctx context.Context, user uuid.UUID) ([]notifyprefs.Membership, error) {
	return s.prefs.Memberships(ctx, user)
}

// ListItems implements InboxStore.
func (s *SQLStore) ListItems(ctx context.Context, user, org uuid.UUID, events []notifyprefs.Event, limit int) ([]Item, error) {
	names := make([]string, len(events))
	for i, e := range events {
		names[i] = string(e)
	}
	rows, err := s.q.ListPersonalItems(ctx, gen.ListPersonalItemsParams{UserID: user, OrgID: org, Events: names, Lim: int32(limit)}) //nolint:gosec // bounded by MaxList
	if err != nil {
		return nil, fmt.Errorf("list personal items: %w", err)
	}
	out := make([]Item, len(rows))
	index := map[uuid.UUID]int{}
	var parents []uuid.UUID
	for i, r := range rows {
		it := Item{ID: r.ID, Event: notifyprefs.Event(r.Event), Summary: r.Summary, Count: int(r.Count), Link: r.Link,
			CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Read: r.ReadAt.Valid}
		if err := decodeSubject(r.Subject, &it.Subject); err != nil {
			return nil, err
		}
		out[i] = it
		if r.Summary {
			index[r.ID] = i
			parents = append(parents, r.ID)
		}
	}
	if len(parents) == 0 {
		return out, nil
	}
	children, err := s.q.ListPersonalItemChildren(ctx, gen.ListPersonalItemChildrenParams{UserID: user, ParentIds: parents, PerParent: MaxChildren})
	if err != nil {
		return nil, fmt.Errorf("list personal item children: %w", err)
	}
	for _, c := range children {
		i, ok := index[db.UUIDOrNil(c.ParentID)]
		if !ok {
			continue
		}
		it := Item{ID: c.ID, Event: notifyprefs.Event(c.Event), Count: 1, Link: c.Link, CreatedAt: c.CreatedAt, UpdatedAt: c.CreatedAt, Read: out[i].Read}
		if err := decodeSubject(c.Subject, &it.Subject); err != nil {
			return nil, err
		}
		out[i].Children = append(out[i].Children, it)
	}
	return out, nil
}

func decodeSubject(raw []byte, into *Subject) error {
	if len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return fmt.Errorf("decode a notification: %w", err)
	}
	return nil
}

// UnreadCounts implements InboxStore.
func (s *SQLStore) UnreadCounts(ctx context.Context, user uuid.UUID) ([]UnreadCount, error) {
	rows, err := s.q.CountPersonalUnread(ctx, user)
	if err != nil {
		return nil, fmt.Errorf("count unread personal items: %w", err)
	}
	out := make([]UnreadCount, len(rows))
	for i, r := range rows {
		out[i] = UnreadCount{OrgID: r.OrgID, Event: notifyprefs.Event(r.Event), Count: int(r.Unread)}
	}
	return out, nil
}

// MarkRead implements InboxStore.
func (s *SQLStore) MarkRead(ctx context.Context, user, id uuid.UUID, now time.Time) (bool, error) {
	n, err := s.q.MarkPersonalItemRead(ctx, gen.MarkPersonalItemReadParams{UserID: user, ID: id, Now: db.NullTime(&now)})
	if err != nil {
		return false, fmt.Errorf("mark personal item read: %w", err)
	}
	if n > 0 {
		return true, nil
	}
	// Already read is found too.
	found, err := s.q.PersonalItemExists(ctx, gen.PersonalItemExistsParams{UserID: user, ID: id})
	if err != nil {
		return false, fmt.Errorf("look up personal item: %w", err)
	}
	return found, nil
}

// MarkAllRead implements InboxStore.
func (s *SQLStore) MarkAllRead(ctx context.Context, user, org uuid.UUID, now time.Time) error {
	_, err := s.q.MarkPersonalItemsRead(ctx, gen.MarkPersonalItemsReadParams{UserID: user, OrgID: org, Now: db.NullTime(&now)})
	if err != nil {
		return fmt.Errorf("mark personal items read: %w", err)
	}
	return nil
}
