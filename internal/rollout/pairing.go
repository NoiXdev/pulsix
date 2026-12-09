package rollout

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
)

// Page is what the public rollout page shows of an open link: its display
// name, never the organization's slug or name.
type Page struct {
	DisplayName string
}

// Page resolves a link token for the public page. Every refusal is
// ErrRefused alike (plan R9).
func (s *Service) Page(ctx context.Context, token string) (Page, error) {
	l, err := s.openLink(ctx, token)
	if err != nil {
		return Page{}, err
	}
	return Page{DisplayName: l.DisplayName}, nil
}

// openLink resolves a token to its open link, or ErrRefused.
func (s *Service) openLink(ctx context.Context, token string) (OpenLink, error) {
	if !s.Status().Available {
		return OpenLink{}, ErrRefused
	}
	id, err := s.parseLinkToken(token)
	if err != nil {
		return OpenLink{}, err
	}
	l, err := s.store.OpenLink(ctx, id, s.now())
	if errors.Is(err, ErrNotFound) {
		return OpenLink{}, ErrRefused
	}
	if err != nil {
		return OpenLink{}, fmt.Errorf("read the link: %w", err)
	}
	return l, nil
}

// Connect is what the connect page shows: the agent URL (also the connect
// string) with a fresh pairing code, and when the code expires.
type Connect struct {
	DisplayName string
	Code        string
	AgentURL    string
	ExpiresAt   time.Time
}

// StartPairing mints a pairing code for the link the token names (the
// visitor pressed "Connect this device"; plan R3).
func (s *Service) StartPairing(ctx context.Context, token string) (Connect, error) {
	l, err := s.openLink(ctx, token)
	if err != nil {
		return Connect{}, err
	}
	code, hash, err := newCode(s.rand)
	if err != nil {
		return Connect{}, err
	}
	id, err := uuid.NewV7FromReader(s.rand)
	if err != nil {
		return Connect{}, fmt.Errorf("pairing id: %w", err)
	}
	expires := s.now().Add(PairingTTL)
	if err := s.store.CreatePairing(db.WithOrgScope(ctx, l.OrgID), l.OrgID, l.ID, id, hash, expires); err != nil {
		return Connect{}, fmt.Errorf("store the pairing code: %w", err)
	}
	return Connect{
		DisplayName: l.DisplayName, Code: code, ExpiresAt: expires,
		AgentURL: AgentURL(s.endpoint.BaseURL, code, s.endpoint.AgentAddress, Fingerprint(s.ca.CAPin())),
	}, nil
}

// PairingInfo is what the agent's confirmation shows (plan R4): the
// link's display name, the host it connects to, the agent address and CA
// fingerprint it will pin, and whether the link allows probing other
// hosts (owner decision 1).
type PairingInfo struct {
	DisplayName   string
	ManagerHost   string
	AgentAddress  string
	CAFingerprint string
	// ServerName is the agent endpoint's certificate name when it differs
	// from AgentAddress's host, else "" (3.137c R10).
	ServerName     string
	ProbingAllowed bool
	ExpiresAt      time.Time
}

// Exchanged is an exchange's answer: the preview plus the enrolment token.
type Exchanged struct {
	PairingInfo
	EnrollmentToken string
	TokenExpiresAt  time.Time
}

// Preview reads a pairing code without consuming it.
func (s *Service) Preview(ctx context.Context, code string) (PairingInfo, error) {
	p, err := s.pairing(ctx, code)
	if err != nil {
		return PairingInfo{}, err
	}
	return s.info(p), nil
}

// pairing is the preview read of a code, or ErrRefused.
func (s *Service) pairing(ctx context.Context, code string) (Pairing, error) {
	if !s.Status().Available {
		return Pairing{}, ErrRefused
	}
	hash, err := codeHash(code)
	if err != nil {
		return Pairing{}, err
	}
	p, err := s.store.PreviewPairing(ctx, hash, s.now())
	if errors.Is(err, ErrNotFound) {
		return Pairing{}, ErrRefused
	}
	if err != nil {
		return Pairing{}, fmt.Errorf("read the pairing code: %w", err)
	}
	return p, nil
}

func (s *Service) info(p Pairing) PairingInfo {
	return PairingInfo{
		DisplayName: p.DisplayName, ManagerHost: s.managerHost(), AgentAddress: s.endpoint.AgentAddress,
		CAFingerprint: Fingerprint(s.ca.CAPin()), ServerName: s.serverName(), ProbingAllowed: p.AllowProbing, ExpiresAt: p.ExpiresAt,
	}
}

// Exchange consumes a pairing code and mints the single-use enrolment
// token bound to its link, in one transaction: two exchanges of one code
// mint one token. linkID names the link for the audit record.
func (s *Service) Exchange(ctx context.Context, code string) (out Exchanged, orgID, linkID uuid.UUID, err error) {
	p, err := s.pairing(ctx, code)
	if err != nil {
		return Exchanged{}, uuid.Nil, uuid.Nil, err
	}
	hash, _ := codeHash(code) // checked by pairing
	now := s.now()
	expires := now.Add(TokenTTL)
	var token string
	err = s.store.InTx(ctx, p.OrgID, func(ctx context.Context) error {
		used, err := s.store.ConsumePairing(ctx, p.OrgID, hash, now)
		if errors.Is(err, ErrNotFound) {
			return ErrRefused
		}
		if err != nil {
			return fmt.Errorf("use the pairing code: %w", err)
		}
		used.OrgID, used.ExpiresAt = p.OrgID, p.ExpiresAt
		p = used
		token, err = s.minter.MintRolloutToken(ctx, p.OrgID, p.LinkID, p.ZoneID, expires)
		if err != nil {
			return fmt.Errorf("mint the enrolment token: %w", err)
		}
		return nil
	})
	if err != nil {
		return Exchanged{}, uuid.Nil, uuid.Nil, err
	}
	return Exchanged{PairingInfo: s.info(p), EnrollmentToken: token, TokenExpiresAt: expires}, p.OrgID, p.LinkID, nil
}
