package statussubs

import (
	"context"
	"net/url"
	"strings"

	"github.com/google/uuid"
)

// Settings reads a page's subscription settings with its counts.
func (s *Service) Settings(ctx context.Context, orgID, pageID uuid.UUID) (PageInfo, Settings, error) {
	p, err := s.d.Store.Page(ctx, orgID, pageID)
	if err != nil {
		return PageInfo{}, Settings{}, err
	}
	st, err := s.settingsOf(ctx, orgID, p)
	return p, st, err
}

func (s *Service) settingsOf(ctx context.Context, orgID uuid.UUID, p PageInfo) (Settings, error) {
	confirmed, pending, err := s.d.Store.Counts(ctx, orgID, p.ID)
	if err != nil {
		return Settings{}, err
	}
	ok, reason, err := s.Available(ctx)
	if err != nil {
		return Settings{}, err
	}
	return Settings{Enabled: p.Enabled, PrivacyURL: p.PrivacyURL, Available: ok, Reason: reason, Confirmed: confirmed, Pending: pending}, nil
}

// SetSettings turns a page's subscriptions on or off and sets its privacy
// link (plan R9), answering the page and its settings before and after.
// Turning them on is refused with *UnavailableError while the installation
// cannot send them; keeping them on is not.
func (s *Service) SetSettings(ctx context.Context, orgID, pageID uuid.UUID, enabled bool, privacyURL string) (p PageInfo, before, after Settings, err error) {
	privacyURL, err = NormalizePrivacyURL(privacyURL)
	if err != nil {
		return PageInfo{}, Settings{}, Settings{}, err
	}
	if p, before, err = s.Settings(ctx, orgID, pageID); err != nil {
		return PageInfo{}, Settings{}, Settings{}, err
	}
	if enabled && !before.Enabled && !before.Available {
		return PageInfo{}, Settings{}, Settings{}, &UnavailableError{Reason: before.Reason}
	}
	if err := s.d.Store.SetSettings(ctx, orgID, pageID, enabled, privacyURL); err != nil {
		return PageInfo{}, Settings{}, Settings{}, err
	}
	after = before
	after.Enabled, after.PrivacyURL = enabled, privacyURL
	p.Enabled, p.PrivacyURL = enabled, privacyURL
	return p, before, after, nil
}

// Subscribers lists the page's subscribers, newest first, at most
// MaxListed, for the page's operators only (plan R14).
func (s *Service) Subscribers(ctx context.Context, orgID, pageID uuid.UUID) (PageInfo, []Subscriber, error) {
	p, err := s.d.Store.Page(ctx, orgID, pageID)
	if err != nil {
		return PageInfo{}, nil, err
	}
	list, err := s.d.Store.List(ctx, orgID, pageID, MaxListed)
	return p, list, err
}

// Remove deletes one of the page's subscribers and answers the page with
// its settings after (the counts the audit records).
func (s *Service) Remove(ctx context.Context, orgID, pageID, id uuid.UUID) (PageInfo, Settings, error) {
	if _, err := s.d.Store.Page(ctx, orgID, pageID); err != nil {
		return PageInfo{}, Settings{}, err
	}
	if err := s.d.Store.Remove(ctx, orgID, pageID, id); err != nil {
		return PageInfo{}, Settings{}, err
	}
	return s.Settings(ctx, orgID, pageID)
}

// NormalizePrivacyURL checks a privacy link (plan R9): empty, or an
// absolute https or http URL with a host and no credentials, at most
// MaxPrivacyURL characters, without spaces or control characters.
func NormalizePrivacyURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if len(s) > MaxPrivacyURL {
		return "", invalid("the privacy link is longer than %d characters", MaxPrivacyURL)
	}
	for _, c := range []byte(s) {
		if c <= ' ' || c == 0x7f {
			return "", invalid("the privacy link must not contain spaces or control characters")
		}
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return "", invalid("the privacy link must be an https or http address")
	}
	return s, nil
}
