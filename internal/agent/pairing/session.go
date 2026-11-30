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

// ErrSessionUsed: a session makes one request; once that request has
// finished, or when it came with a link, it makes no other (re-review A).
var ErrSessionUsed = errors.New("this page was already used; open the Pulsix Agent app to start again")

// Session limits (plan R18). A grant is the one-time secret the
// peer-checked hand-off hands out; the page exchanges it for a session
// cookie at once. At most grantsPerMinute grants a minute: every link a
// website opens costs one.
const (
	grantTTL        = 2 * time.Minute
	sessionTTL      = 10 * time.Minute
	maxGrants       = 8
	maxSessions     = 16
	grantsPerMinute = 10
)

type grant struct {
	link    string
	expires time.Time
}

// session is one browser's right to act on the pairing page (plan R18,
// re-review A). Its cookie is sent only below its own secret path, it
// makes exactly one request, and once that request has finished
// (connected, failed, cancelled, unusable) it can only show the outcome.
type session struct {
	expires time.Time
	path    string
	request string
	done    bool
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

// Redeem exchanges a grant's secret, once, for a session (the cookie
// value) bound to a secret path, and submits the link the grant carried.
func (s *Service) Redeem(secret string) (cookie, path string, err error) {
	s.mu.Lock()
	s.pruneSessionsLocked(s.opts.Now())
	g, ok := s.grants[secretKey(secret)]
	delete(s.grants, secretKey(secret))
	active := s.active
	s.mu.Unlock()
	switch {
	case !active:
		return "", "", ErrEnrolled
	case !ok:
		return "", "", ErrNoSession
	}
	cookie, path, err = s.startSession()
	if err != nil {
		return "", "", err
	}
	if g.link != "" {
		_, err = s.Submit(cookie, g.link)
	}
	return cookie, path, err
}

// startSession opens a session; the oldest goes when there are too many.
func (s *Service) startSession() (cookie, path string, err error) {
	if cookie, err = s.newSecret(); err != nil {
		return "", "", err
	}
	if path, err = s.newID(); err != nil {
		return "", "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.sessions) >= maxSessions {
		oldest := ""
		for k, ss := range s.sessions {
			if oldest == "" || ss.expires.Before(s.sessions[oldest].expires) {
				oldest = k
			}
		}
		delete(s.sessions, oldest)
	}
	s.sessions[secretKey(cookie)] = &session{expires: s.opts.Now().Add(sessionTTL), path: path}
	return cookie, path, nil
}

// SessionPath is a live session's secret path, the page's base for it.
func (s *Service) SessionPath(cookie string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ss := s.sessionLocked(cookie)
	if ss == nil {
		return "", false
	}
	return ss.path, true
}

// SessionRequest is the one request a session made, "" before it made it.
func (s *Service) SessionRequest(cookie string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ss := s.sessionLocked(cookie); ss != nil {
		return ss.request
	}
	return ""
}

// sessionLocked is a live session, nil for none; s.mu is held. Each use
// moves its end to sessionTTL from now: an idle session ends after ten
// minutes, a page that refreshes while connecting keeps its own.
func (s *Service) sessionLocked(cookie string) *session {
	if cookie == "" {
		return nil
	}
	ss, ok := s.sessions[secretKey(cookie)]
	now := s.opts.Now()
	if !ok || !now.Before(ss.expires) {
		return nil
	}
	ss.expires = now.Add(sessionTTL)
	return ss
}

// finishLocked ends the actions of the session whose request id has
// finished; s.mu is held.
func (s *Service) finishLocked(id string) {
	for _, ss := range s.sessions {
		if ss.request == id {
			ss.done = true
		}
	}
}

// pruneSessionsLocked drops expired grants and sessions; s.mu is held.
func (s *Service) pruneSessionsLocked(now time.Time) {
	for k, g := range s.grants {
		if !now.Before(g.expires) {
			delete(s.grants, k)
		}
	}
	for k, ss := range s.sessions {
		if !now.Before(ss.expires) {
			delete(s.sessions, k)
		}
	}
}
