package statussubs

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"

	"github.com/google/uuid"
)

// Subscribe asks for address to get the mails of the page t names (plan
// R4). The result is the same whether the address is new, pending or
// confirmed: nil, or ErrInvalidAddress for an address no mail can go to,
// or ErrNotFound for a page that is not published with the switch on.
func (s *Service) Subscribe(ctx context.Context, t Target, address string) error {
	email, err := NormalizeAddress(address)
	if err != nil {
		return err
	}
	orgID, pageID, err := s.d.Store.SubscribablePage(ctx, t)
	if err != nil {
		return err
	}
	now := s.stamp()
	return s.d.Store.InTx(ctx, orgID, func(ctx context.Context) error {
		cur, err := s.d.Store.LockSubscriber(ctx, orgID, pageID, email)
		switch {
		case errors.Is(err, ErrNotFound):
			id, nonce := s.newID(), s.nonce()
			confirm, _ := HashToken(s.d.Keys.ConfirmToken(id, nonce))
			unsub, _ := HashToken(s.d.Keys.UnsubscribeToken(id))
			added, err := s.d.Store.InsertSubscriber(ctx, NewSubscriber{
				OrgID: orgID, PageID: pageID, ID: id, Email: email, Nonce: nonce, ConfirmHash: confirm, UnsubscribeHash: unsub,
				Now: now, Expires: now.Add(ConfirmValidity),
			})
			if err != nil || !added {
				return err
			}
			return s.d.Store.QueueConfirmMail(ctx, orgID, id, s.newID())
		case err != nil:
			return err
		case cur.ConfirmedAt != nil, now.Sub(cur.ConfirmSentAt) < ConfirmResend:
			return nil
		}
		nonce := s.nonce()
		confirm, _ := HashToken(s.d.Keys.ConfirmToken(cur.ID, nonce))
		if err := s.d.Store.RenewSubscriber(ctx, orgID, cur.ID, nonce, confirm, now, now.Add(ConfirmValidity)); err != nil {
			return err
		}
		return s.d.Store.QueueConfirmMail(ctx, orgID, cur.ID, s.newID())
	})
}

// Confirm confirms the address a confirmation link names (plan R5),
// answering the page's name; ok is false for a malformed, unknown, used or
// expired link.
func (s *Service) Confirm(ctx context.Context, token string) (pageName string, ok bool, err error) {
	hash, valid := HashToken(token)
	if !valid {
		return "", false, nil
	}
	row, err := s.d.Store.FindByConfirmHash(ctx, hash)
	if errors.Is(err, ErrNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	now := s.stamp()
	if subtle.ConstantTimeCompare(row.Hash, hash) != 1 || row.ExpiresAt == nil || !now.Before(*row.ExpiresAt) {
		return "", false, nil
	}
	done, err := s.d.Store.Confirm(ctx, row.ID, hash, now)
	if err != nil || !done {
		return "", false, err
	}
	return row.PageName, true, nil
}

// Unsubscribe deletes the subscriber an unsubscribe link names (plan R5)
// and reports whether it did. A forged token is refused before any read;
// an unknown one is no error: the visitor's answer never says whether there
// was a subscriber, but the caller counts the misses (fix round 1, I2).
func (s *Service) Unsubscribe(ctx context.Context, token string) (bool, error) {
	named, ok := s.d.Keys.UnsubscribeID(token)
	if !ok {
		return false, nil
	}
	hash, _ := HashToken(token)
	id, stored, err := s.d.Store.FindByUnsubscribeHash(ctx, hash)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if subtle.ConstantTimeCompare(stored, hash) != 1 || id != named {
		return false, nil
	}
	if err := s.d.Store.DeleteSubscriber(ctx, id); err != nil {
		return false, fmt.Errorf("unsubscribe: %w", err)
	}
	return true, nil
}

// UnsubscribeID is the subscriber an unsubscribe token this installation
// issued names, without reading anything (fix rounds 1 and 2, I2, N1).
func (s *Service) UnsubscribeID(token string) (uuid.UUID, bool) {
	return s.d.Keys.UnsubscribeID(token)
}
