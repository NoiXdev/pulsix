package pairing

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"
)

// The service's own refusals.
var (
	// ErrEnrolled: this agent is connected and refuses any pairing (plan
	// R9).
	ErrEnrolled = errors.New("this device is already connected")
	// ErrUnknownRequest: no such request, or it expired.
	ErrUnknownRequest = errors.New("no such pairing request")
	// ErrEnrolFailed wraps the loop's enrolment failure for the page.
	ErrEnrolFailed = errors.New("the manager refused to enrol this device")
	// ErrAgentUnreachable: the agent endpoint did not answer until the
	// enrolment's deadline (review finding 3).
	ErrAgentUnreachable = errors.New("the manager's agent endpoint could not be reached")
	// ErrCertName: the agent endpoint's certificate names another host.
	ErrCertName = errors.New("the manager's certificate does not match its agent address")
)

// Pairer makes the two pairing calls (Client in production).
type Pairer interface {
	Preview(ctx context.Context, l Link) (Info, error)
	Exchange(ctx context.Context, l Link) (Exchanged, error)
}

// Status is where a request stands.
type Status int

// The request states.
const (
	// StatusAsk: the preview answered; waiting for the user's yes.
	StatusAsk Status = iota
	// StatusUnusable: the preview failed; nothing can be confirmed.
	StatusUnusable
	// StatusConnecting: confirmed; the exchange or the enrolment runs.
	StatusConnecting
	StatusConnected
	StatusFailed
	StatusCancelled
	// StatusPreviewing: the request holds its slot while the preview
	// runs in the background.
	StatusPreviewing
)

// View is a request as the page shows it.
type View struct {
	ID     string
	Status Status
	Info   Info
	// Err is why the request is unusable or failed.
	Err error
}

// Result is a confirmed, exchanged request for the loop to enrol with.
type Result struct {
	// ID names the request, for Report.
	ID     string
	Token  string
	Record Record
}

// Request limits (plan R5).
const (
	requestTTL      = 10 * time.Minute
	maxOpenRequests = 8
	exchangeTimeout = 20 * time.Second
)

// Options are the service's dependencies.
type Options struct {
	Now  func() time.Time
	Rand io.Reader
	Log  *slog.Logger
	// PageURL is the pairing page's base URL on loopback
	// ("http://127.0.0.1:8742"), "" while no page is served. The hand-off
	// answers with it.
	PageURL func() string
	// ForgetCommand is what an administrator runs to forget a lapsed
	// pairing, as the page shows it.
	ForgetCommand string
}

type request struct {
	View
	link Link
	// touched is when the request last changed; it expires requestTTL
	// later, so the page can still say how it ended.
	touched time.Time
	// owner is the session that made the request (its secretKey); only
	// that session sees and decides it.
	owner string
}

// Service holds the pairing requests of an agent awaiting pairing. It is
// safe for concurrent use: the page and the hand-off create and confirm,
// the loop takes results and reports the enrolment's outcome.
type Service struct {
	pairer  Pairer
	opts    Options
	results chan Result
	ctx     context.Context
	stop    context.CancelFunc
	wg      sync.WaitGroup

	mu         sync.Mutex
	active     bool
	busy       bool
	reqs       map[string]*request
	grants     map[string]grant
	sessions   map[string]*session
	grantTimes []time.Time
	// lockSrc reads a lapsed pairing's lock (SetLock).
	lockSrc func() *Lock
}

// New builds the service, inactive until SetActive(true).
func New(p Pairer, opts Options) *Service {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Rand == nil {
		opts.Rand = rand.Reader
	}
	if opts.Log == nil {
		opts.Log = slog.New(slog.DiscardHandler)
	}
	if opts.ForgetCommand == "" {
		opts.ForgetCommand = "sudo pulsix-agent pair --forget"
	}
	if opts.PageURL == nil {
		opts.PageURL = func() string { return "" }
	}
	ctx, stop := context.WithCancel(context.Background())
	return &Service{pairer: p, opts: opts, results: make(chan Result, 1), ctx: ctx, stop: stop,
		reqs: map[string]*request{}, grants: map[string]grant{}, sessions: map[string]*session{}}
}

// SetActive opens (true: the agent awaits pairing) or closes pairing.
// Closed, nothing new is accepted; requests already made stay readable
// until they expire, so the page can say how they ended.
func (s *Service) SetActive(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.active = on
}

// Lock is what a lapsed earlier pairing left behind (owner decision on
// R20, 2026-11-30): the organization's name and its server's CA. Only a
// link of that CA is taken; a Lock without a CA (a record from before the
// CA was kept, or an unreadable one) takes none until the record is
// forgotten.
type Lock struct {
	DisplayName   string
	CAFingerprint string
}

// ErrPairedElsewhere: the device still belongs to the server it was
// paired with, and the link names another.
var ErrPairedElsewhere = errors.New("this device belongs to another server until its pairing is forgotten")

// SetLock installs where the lapsed pairing is read from; src is asked on
// every use, so removing the record (pair --forget) lifts it at once. A
// nil src, or one that answers nil, means no lock.
func (s *Service) SetLock(src func() *Lock) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lockSrc = src
}

// currentLock is the lock now, nil for none. It reads outside s.mu.
func (s *Service) currentLock() *Lock {
	s.mu.Lock()
	src := s.lockSrc
	s.mu.Unlock()
	if src == nil {
		return nil
	}
	lk := src()
	if lk != nil {
		lk.DisplayName = CleanDisplayName(lk.DisplayName)
	}
	return lk
}

// Active reports whether the agent awaits pairing.
func (s *Service) Active() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active
}

// Results delivers confirmed, exchanged requests.
func (s *Service) Results() <-chan Result { return s.results }

// PageURL is the pairing page's base URL, "" while none is served.
func (s *Service) PageURL() string { return s.opts.PageURL() }

// Submit makes a request from a connect link. The request takes its slot
// at once, under the lock, so concurrent submits cannot overrun the limit
// (review finding 7); the preview runs in the background, and a preview
// that fails leaves an unusable request whose page says why.
func (s *Service) Submit(session, raw string) (string, error) {
	l, err := ParseLink(raw)
	if err != nil {
		return "", err
	}
	if lk := s.currentLock(); lk != nil && (lk.CAFingerprint == "" || lk.CAFingerprint != l.CAFingerprint) {
		return "", ErrPairedElsewhere
	}
	id, err := s.newID()
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.active {
		return "", ErrEnrolled
	}
	ss := s.sessionLocked(session)
	switch {
	case ss == nil:
		return "", ErrNoSession
	case ss.done || ss.request != "":
		return "", ErrSessionUsed
	}
	s.pruneLocked()
	if len(s.reqs) >= maxOpenRequests {
		return "", ErrBusy
	}
	s.reqs[id] = &request{View: View{ID: id, Status: StatusPreviewing}, link: l, touched: s.opts.Now(), owner: secretKey(session)}
	ss.request = id
	s.wg.Add(1)
	go s.preview(id, l)
	return id, nil
}

// preview fetches what the confirmation shows.
func (s *Service) preview(id string, l Link) {
	defer s.wg.Done()
	ctx, cancel := context.WithTimeout(s.ctx, callTimeout)
	defer cancel()
	info, err := s.pairer.Preview(ctx, l)
	if err != nil {
		s.opts.Log.Warn("a pairing request cannot be used", "rollout_host", l.Host(), "err", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.reqs[id]
	if !ok || r.Status != StatusPreviewing {
		return
	}
	r.touched = s.opts.Now()
	if err != nil {
		r.Status, r.Err = StatusUnusable, err
		s.finishLocked(id)
		return
	}
	r.Status, r.Info = StatusAsk, info
}

func (s *Service) newID() (string, error) {
	b := make([]byte, 16)
	if _, err := io.ReadFull(s.opts.Rand, b); err != nil {
		return "", fmt.Errorf("draw a request id: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// pruneLocked drops expired requests; s.mu is held.
func (s *Service) pruneLocked() {
	now := s.opts.Now()
	for id, r := range s.reqs {
		if r.Status != StatusConnecting && now.Sub(r.touched) >= requestTTL {
			delete(s.reqs, id)
		}
	}
}

// Get returns a request's view to the session that made it.
func (s *Service) Get(session, id string) (View, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	r, ok := s.ownedLocked(session, id)
	if !ok {
		return View{}, false
	}
	return r.View, true
}

// ownedLocked is the request id when session made it; s.mu is held.
func (s *Service) ownedLocked(session, id string) (*request, bool) {
	r, ok := s.reqs[id]
	ss := s.sessionLocked(session)
	if !ok || ss == nil || ss.request != id || r.owner != secretKey(session) {
		return nil, false
	}
	return r, true
}

// actionableLocked is ownedLocked for a session whose request has not
// finished; s.mu is held.
func (s *Service) actionableLocked(session, id string) (*request, bool) {
	r, ok := s.ownedLocked(session, id)
	if !ok || s.sessionLocked(session).done {
		return nil, false
	}
	return r, true
}

// Confirm is the user's yes, from the session that made the request: the exchange starts in the background, and
// its result goes to the loop. Only a request waiting for its answer can
// be confirmed, and only one at a time.
func (s *Service) Confirm(session, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	r, ok := s.actionableLocked(session, id)
	switch {
	case !s.active:
		return ErrEnrolled
	case !ok:
		return ErrUnknownRequest
	case r.Status != StatusAsk:
		return nil // already decided; the page shows how
	case s.busy:
		return ErrBusy
	}
	r.Status, r.touched, s.busy = StatusConnecting, s.opts.Now(), true
	s.wg.Add(1)
	go s.exchange(r.ID, r.link, r.Info)
	return nil
}

// exchange runs a confirmed request's exchange and hands the result on.
func (s *Service) exchange(id string, l Link, asked Info) {
	defer s.wg.Done()
	ctx, cancel := context.WithTimeout(s.ctx, exchangeTimeout)
	defer cancel()
	ex, err := s.pairer.Exchange(ctx, l)
	if err != nil {
		s.opts.Log.Warn("the pairing exchange failed", "rollout_host", l.Host(), "err", err)
		s.Report(id, err)
		return
	}
	if s.Cancelled(id) {
		// The no came while the code was exchanged: nothing is enrolled.
		s.Report(id, nil)
		return
	}
	res := Result{ID: id, Token: ex.Token, Record: Record{
		ManagerAddr: ex.AgentAddress, ServerName: ex.ServerName,
		// The yes covered probing only if the question said so, and the
		// link must still allow it (owner decision 1).
		Probing:     asked.ProbingAllowed && ex.ProbingAllowed,
		DisplayName: asked.DisplayName, RolloutHost: l.Host(), PairedAt: s.opts.Now(),
		CAFingerprint: l.CAFingerprint,
	}}
	select {
	case s.results <- res:
	case <-s.ctx.Done():
	}
}

// Cancel is the user's no. While connecting it stops the enrolment at its
// next attempt (the loop asks Cancelled); one that already succeeded
// stays connected.
func (s *Service) Cancel(session, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.actionableLocked(session, id)
	if !ok {
		return ErrUnknownRequest
	}
	switch r.Status {
	case StatusAsk, StatusUnusable, StatusPreviewing, StatusConnecting:
		r.Status, r.touched = StatusCancelled, s.opts.Now()
		s.finishLocked(id)
	}
	return nil
}

// Cancelled reports that the user withdrew a request.
func (s *Service) Cancelled(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.reqs[id]
	return ok && r.Status == StatusCancelled
}

// Report records how a confirmed request ended without an enrolment: nil
// after a cancel, an error failed (the loop wraps enrolment failures in
// ErrEnrolFailed, ErrAgentUnreachable or ErrCertName). Enrolled records
// the success.
func (s *Service) Report(id string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.busy = false
	r, ok := s.reqs[id]
	if !ok {
		return
	}
	r.touched = s.opts.Now()
	s.finishLocked(id)
	switch {
	case r.Status == StatusCancelled && !errors.Is(err, errEnrolled):
		// Withdrawn: it stays cancelled however the attempt ended.
	case err == nil, errors.Is(err, errEnrolled):
		r.Status, r.Err = StatusConnected, nil
	default:
		r.Status, r.Err = StatusFailed, err
	}
}

// errEnrolled is what Enrolled reports: the device is connected, even if
// its user cancelled too late.
var errEnrolled = errors.New("enrolled")

// Enrolled records that a confirmed request's enrolment succeeded.
func (s *Service) Enrolled(id string) { s.Report(id, errEnrolled) }

// Close stops exchanges in flight and waits for them.
func (s *Service) Close() {
	s.stop()
	s.wg.Wait()
}
