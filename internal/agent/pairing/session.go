package pairing

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"time"
)

// ErrNoSession: the page was not opened through the hand-off, so its
// caller is not known to be the device's user (review finding 1).
var ErrNoSession = errors.New("this page was not opened by the person at this device")

// Session limits (plan R18). A grant is the one-time secret the
// peer-checked hand-off hands out; the page exchanges it for a session
// cookie at once. At most grantsPerMinute grants a minute: every link a
// website opens costs one.
const (
	grantTTL        = 2 * time.Minute
	sessionTTL      = 30 * time.Minute
	maxGrants       = 8
	maxSessions     = 8
	grantsPerMinute = 10
)

type grant struct {
	link    string
	expires time.Time
}

// secretKey is how secrets and sessions are kept: their SHA-256, so the
// maps hold nothing a memory read could replay and lookups compare hashes.
func secretKey(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return string(sum[:])
}

func (s *Service) newSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := io.ReadFull(s.opts.Rand, b); err != nil {
		return "", fmt.Errorf("draw a pairing secret: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// Grant issues a one-time secret for the pairing page, carrying a connect
// link ("" opens the paste form). Only the hand-off, which knows its
// caller is root or the console user, calls it. Nothing is previewed yet:
// the agent contacts no manager before that person's browser opens the
// page (review finding 7).
func (s *Service) Grant(link string) (string, error) {
	if link != "" {
		if _, err := ParseLink(link); err != nil {
			return "", err
		}
	}
	secret, err := s.newSecret()
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.active {
		return "", ErrEnrolled
	}
	now := s.opts.Now()
	s.pruneSessionsLocked(now)
	recent := s.grantTimes[:0]
	for _, t := range s.grantTimes {
		if now.Sub(t) < time.Minute {
			recent = append(recent, t)
		}
	}
	s.grantTimes = recent
	if len(s.grantTimes) >= grantsPerMinute || len(s.grants) >= maxGrants {
		return "", ErrBusy
	}
	s.grantTimes = append(s.grantTimes, now)
	s.grants[secretKey(secret)] = grant{link: link, expires: now.Add(grantTTL)}
	return secret, nil
}

// Redeem exchanges a grant's secret, once, for a session, and submits the
// link it carried; reqID is "" without one.
func (s *Service) Redeem(secret string) (session, reqID string, err error) {
	session, err = s.newSecret()
	if err != nil {
		return "", "", err
	}
	s.mu.Lock()
	now := s.opts.Now()
	s.pruneSessionsLocked(now)
	g, ok := s.grants[secretKey(secret)]
	delete(s.grants, secretKey(secret))
	if !s.active {
		s.mu.Unlock()
		return "", "", ErrEnrolled
	}
	if !ok {
		s.mu.Unlock()
		return "", "", ErrNoSession
	}
	if len(s.sessions) >= maxSessions {
		oldest := ""
		for k, exp := range s.sessions {
			if oldest == "" || exp.Before(s.sessions[oldest]) {
				oldest = k
			}
		}
		delete(s.sessions, oldest)
	}
	s.sessions[secretKey(session)] = now.Add(sessionTTL)
	s.mu.Unlock()
	if g.link == "" {
		return session, "", nil
	}
	reqID, err = s.Submit(session, g.link)
	return session, reqID, err
}

// HasSession reports a live session.
func (s *Service) HasSession(session string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionLocked(session)
}

// sessionLocked reports a live session; s.mu is held.
func (s *Service) sessionLocked(session string) bool {
	if session == "" {
		return false
	}
	exp, ok := s.sessions[secretKey(session)]
	return ok && s.opts.Now().Before(exp)
}

// pruneSessionsLocked drops expired grants and sessions; s.mu is held.
func (s *Service) pruneSessionsLocked(now time.Time) {
	for k, g := range s.grants {
		if !now.Before(g.expires) {
			delete(s.grants, k)
		}
	}
	for k, exp := range s.sessions {
		if !now.Before(exp) {
			delete(s.sessions, k)
		}
	}
}
