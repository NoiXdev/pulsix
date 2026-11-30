// Pairing an unenrolled agent through a rollout link (backlog 3.137c,
// plan docs/superpowers/plans/2026-11-30-agent-pairing-3.137c.md). An
// agent started with --pairing, without an identity, a token or a manager
// address, waits here instead of stopping: its loopback page (the status
// page's listener) and the URL handler's socket create requests, the
// device's user confirms one, and the exchanged token enrols the agent
// through the usual token flow. The pairing record keeps the manager's
// address and the user's answer about probing other hosts.
package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/noixdev/pulsix/internal/agent/pairing"
)

// pairingListen is where the pairing page listens while agent.yaml asks
// for no status page: the status page's documented loopback default.
const pairingListen = "127.0.0.1:8742"

// pairingEnrolTimeout bounds a paired enrolment's retries: the exchanged
// token is valid for fifteen minutes, and nobody waits longer on a page
// that says "Connecting" (review finding 3).
const pairingEnrolTimeout = 10 * time.Minute

// pairingGrace keeps the page up after a pairing, so the browser that
// asked sees the outcome before the listener closes.
const pairingGrace = 2 * time.Minute

// withPairer replaces the pairing calls (tests: a fake manager).
func withPairer(p pairing.Pairer) LoopOption { return func(l *Loop) { l.pairer = p } }

// withAfterPairingResult runs fn as soon as the loop has taken a
// confirmed pairing's result, before anything is written (tests).
func withAfterPairingResult(fn func()) LoopOption {
	return func(l *Loop) { l.afterPairingResult = fn }
}

// errPairingCancelled: the device's user withdrew the pairing before its
// enrolment started.
var errPairingCancelled = errors.New("the pairing was cancelled")

// withHandoff replaces the hand-off socket's path and policy; an empty
// path opens none.
func withHandoff(path string, allow func(uint32) bool) LoopOption {
	return func(l *Loop) { l.handoffPath, l.handoffAllow, l.handoffSet = path, allow, true }
}

// newPairing builds the pairing service when --pairing is set; the loop
// pairs only when the environment names neither a manager nor a token
// (plan R1).
func (l *Loop) newPairing() {
	if !l.cfg.Pairing {
		return
	}
	l.pairable = l.cfg.ManagerAddr == "" && l.cfg.EnrollToken == ""
	if l.pairer == nil {
		l.pairer = pairing.NewClient(nil)
	}
	if !l.handoffSet {
		l.handoffPath, l.handoffAllow = pairing.DefaultHandoffSocket, pairing.ConsoleUserOrRoot
	}
	l.pairing = pairing.New(l.pairer, pairing.Options{
		Now: l.now, Log: l.log, ForgetCommand: forgetCommand(),
		PageURL: func() string { return l.statusPage.LoopbackURL() },
	})
}

// pairingPage is what the status page mounts under /pair: nil without
// --pairing, so the page then has no /pair at all.
func (l *Loop) pairingPage() statusPairing {
	if l.pairing == nil {
		return nil
	}
	return pairingHandler{svc: l.pairing, h: l.pairing.Handler()}
}

// statusPairing is statuspage.Pairing, named here so a nil value stays a
// nil interface.
type statusPairing interface {
	http.Handler
	Active() bool
}

type pairingHandler struct {
	svc *pairing.Service
	h   http.Handler
}

func (p pairingHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) { p.h.ServeHTTP(w, r) }
func (p pairingHandler) Active() bool                                     { return p.svc.Active() }

// restorePairing picks up an earlier pairing at start: with --pairing and
// no manager in the environment, a valid identity connects to the address
// its pairing record names. A record without a valid identity is ignored
// (the agent awaits pairing again, plan R2).
func (l *Loop) restorePairing(id *Identity) error {
	if !l.pairable {
		return nil
	}
	valid := id.Valid(l.now())
	rec, err := pairing.LoadRecord(l.cfg.DataDir)
	switch {
	case err != nil && valid:
		return fmt.Errorf("%w: %v", ErrSetupFailed, err)
	case err != nil:
		// Unreadable: strict, like a record without a CA (owner decision
		// on R20): only pair --forget opens the device again.
		l.log.Warn("the pairing record is unreadable; the device pairs again only after pair --forget", "err", err)
		l.pairing.SetLock(l.lapsedLock)
		return nil
	case rec == nil && valid:
		return fmt.Errorf("%w: an agent identity exists in %s but no manager address: set %s, or remove the identity files to pair again",
			ErrSetupFailed, l.cfg.DataDir, envManagerAddr)
	case rec == nil:
		return nil
	case !valid:
		// Its certificate lapsed: it waits to be paired again, by the
		// server it was paired with only, until an administrator forgets
		// the pairing (owner decision on R20, 2026-11-30).
		l.log.Warn("this device's earlier connection has expired; it waits to be paired again by the same server",
			"previous", rec.DisplayName, "same_ca_only", rec.CAFingerprint != "")
		l.pairing.SetLock(l.lapsedLock)
		return nil
	}
	l.usePairing(*rec)
	return nil
}

// lapsedLock reads the lapsed pairing's lock from the record each time,
// so pair --forget, which removes it, lifts the lock at once.
func (l *Loop) lapsedLock() *pairing.Lock {
	rec, err := pairing.LoadRecord(l.cfg.DataDir)
	switch {
	case err != nil:
		return &pairing.Lock{}
	case rec == nil:
		return nil
	}
	return &pairing.Lock{DisplayName: rec.DisplayName, CAFingerprint: rec.CAFingerprint}
}

// forgetCommand is the command the page shows for forgetting a lapsed
// pairing: this binary's own path, which a Mac does not have on PATH.
func forgetCommand() string {
	exe, err := os.Executable()
	if err != nil || strings.ContainsAny(exe, " \t'\"") {
		return "sudo pulsix-agent pair --forget"
	}
	return "sudo " + exe + " pair --forget"
}

// usePairing points the agent at a pairing's manager and applies its
// probing answer at once.
func (l *Loop) usePairing(rec pairing.Record) {
	l.setEndpoint(rec.ManagerAddr, rec.ServerName)
	l.localMu.Lock()
	defer l.localMu.Unlock()
	l.paired = &rec
	set, state := l.secrets.Current()
	l.applyProbePolicy(set, state)
}

// endpointSetter is the production dialer's way to follow a pairing.
type endpointSetter interface {
	SetEndpoint(addr, serverName string)
}

// setEndpoint changes the manager the agent dials.
func (l *Loop) setEndpoint(addr, serverName string) {
	l.endpointMu.Lock()
	l.cfg.ManagerAddr, l.cfg.ServerName = addr, serverName
	l.endpointMu.Unlock()
	if d, ok := l.dial.(endpointSetter); ok {
		d.SetEndpoint(addr, serverName)
	}
}

// managerAddr is the manager's address, safe from any goroutine.
func (l *Loop) managerAddr() string {
	l.endpointMu.Lock()
	defer l.endpointMu.Unlock()
	return l.cfg.ManagerAddr
}

// awaitPairing opens pairing and waits for a confirmed, exchanged request;
// false is shutdown.
func (l *Loop) awaitPairing(ctx context.Context) (pairing.Result, bool) {
	l.pairing.SetActive(true)
	l.lookAndApplyLocal() // the page's default listener
	l.statusPage.AwaitStart()
	l.openHandoff()
	page := l.pairing.PageURL()
	if page != "" {
		page += "/pair"
	}
	l.log.InfoContext(ctx, "this agent is not connected yet and waits to be paired: open the connection page on this device and choose Connect, or paste its connect string into the pairing page",
		"pairing_page", page)
	select {
	case <-ctx.Done():
		return pairing.Result{}, false
	case res := <-l.pairing.Results():
		return res, true
	}
}

// openHandoff opens the URL handler's socket, once; a failure only costs
// the URL handler (the page still takes a pasted connect string).
func (l *Loop) openHandoff() {
	if l.handoff != nil || l.handoffPath == "" {
		return
	}
	h, err := l.pairing.ListenHandoff(l.handoffPath, l.handoffAllow)
	if err != nil {
		l.log.Warn("the pairing hand-off socket could not be opened; the connect string still works on the pairing page", "err", err)
		return
	}
	l.handoff = h
}

func (l *Loop) closeHandoff() {
	if l.handoff != nil {
		l.handoff.Close()
		l.handoff = nil
	}
}

// beginEnrolment takes a confirmed pairing: the record is written first,
// so an identity never exists without its manager address, then the
// endpoint and the token are set for the enrolment.
func (l *Loop) beginEnrolment(res pairing.Result) error {
	// A no that came after the exchange wins: nothing is written or
	// enrolled (re-review B).
	if l.pairing.Cancelled(res.ID) {
		l.pairing.Report(res.ID, nil)
		return errPairingCancelled
	}
	if err := ensureDataDir(l.protect, l.cfg.DataDir, l.cfg.DataDirIsDefault, l.cfg.SecretsPath, l.log); err != nil {
		return err
	}
	if err := pairing.SaveRecord(l.cfg.DataDir, res.Record); err != nil {
		return fmt.Errorf("%w: %v", ErrSetupFailed, err)
	}
	l.usePairing(res.Record)
	l.cfg.EnrollToken = res.Token
	l.pairingID = res.ID
	l.pairingDeadline = l.now().Add(pairingEnrolTimeout)
	l.log.Info("pairing confirmed on this device; enrolling", "manager", res.Record.ManagerAddr,
		"rollout_host", res.Record.RolloutHost, "probing_consent", res.Record.Probing)
	return nil
}

// pairingEnrolled ends a pairing that enrolled: the request reads
// "connected", nothing new is accepted, the socket closes, and the
// default page stays a little longer for the browser that asked.
func (l *Loop) pairingEnrolled() {
	if l.pairingID == "" {
		return
	}
	l.pairing.Enrolled(l.pairingID)
	l.pairingID = ""
	l.pairing.SetActive(false)
	l.closeHandoff()
	l.localMu.Lock()
	l.pairingGraceUntil = l.now().Add(pairingGrace)
	l.localMu.Unlock()
}

// pairingWithdrawn ends a paired enrolment its user cancelled, before the
// next attempt is made (re-review B); false when there is none.
func (l *Loop) pairingWithdrawn() bool {
	if l.pairingID == "" || !l.pairing.Cancelled(l.pairingID) {
		return false
	}
	l.log.Info("connecting this device was cancelled; it waits to be paired again")
	l.endPairing(nil)
	return true
}

// pairingRefused turns an enrolment refusal of a paired token back into
// awaiting pairing (plan R7): the page says why, the token and the address
// are dropped. False when the enrolment was not a pairing's.
func (l *Loop) pairingRefused(err error) bool {
	if l.pairingID == "" {
		return false
	}
	cause := pairing.ErrEnrolFailed
	if certNameMismatch(err) {
		cause = pairing.ErrCertName
	}
	l.log.Warn("the manager refused to enrol this device; it waits to be paired again", "cause", cause, "err", err)
	l.endPairing(fmt.Errorf("%w: %v", cause, err))
	return true
}

// pairingGiveUp decides, after a paired enrolment failed in a way that is
// otherwise retried, whether to stop (review finding 3): when the user
// cancelled, when the agent endpoint's certificate names another host (a
// setting, not a passing fault), or when the enrolment's deadline passed.
// Stopping returns the agent to awaiting pairing with the cause on the
// page. False keeps retrying, and always for an enrolment by a configured
// token.
func (l *Loop) pairingGiveUp(err error) bool {
	if l.pairingID == "" {
		return false
	}
	var cause error
	switch {
	case l.pairing.Cancelled(l.pairingID):
		l.log.Info("connecting this device was cancelled; it waits to be paired again")
	case certNameMismatch(err):
		cause = pairing.ErrCertName
	case !l.now().Before(l.pairingDeadline):
		cause = pairing.ErrAgentUnreachable
	default:
		return false
	}
	if cause != nil {
		l.log.Warn("connecting this device failed; it waits to be paired again", "cause", cause, "err", err)
		cause = fmt.Errorf("%w: %v", cause, err)
	}
	l.endPairing(cause)
	return true
}

// certNameMismatch reports a TLS failure because the server certificate
// names another host (x509.HostnameError's texts, which reach the loop
// inside a transport error).
func certNameMismatch(err error) bool {
	msg := err.Error()
	for _, s := range []string{"certificate is valid for", "certificate is not valid for any names", "doesn't contain any IP SANs"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

// endPairing ends a paired enrolment that did not enrol: the request
// reads why (nil keeps a cancelled one cancelled), the token and the
// address are dropped, and the agent awaits pairing again.
func (l *Loop) endPairing(cause error) {
	l.pairing.Report(l.pairingID, cause)
	l.pairingID = ""
	l.cfg.EnrollToken = ""
	l.setEndpoint("", "")
	l.localMu.Lock()
	l.paired = nil
	l.localMu.Unlock()
}

// pairingSetupFailed reports a local failure to the waiting page before
// the loop stops.
func (l *Loop) pairingSetupFailed(err error) {
	if l.pairingID != "" && errors.Is(err, ErrSetupFailed) {
		l.pairing.Report(l.pairingID, fmt.Errorf("%w: %v", pairing.ErrEnrolFailed, err))
		l.pairingID = ""
	}
}

// pairingPageWanted reports that the pairing page needs its default
// listener: while pairing is open, and for a grace period after it
// enrolled. localMu is held.
func (l *Loop) pairingPageWanted() bool {
	return l.pairing != nil && (l.pairing.Active() || l.now().Before(l.pairingGraceUntil))
}

// probeConsentRefused reports that a paired agent's user did not agree to
// probing other hosts (owner decision 1); localMu is held.
func (l *Loop) probeConsentRefused() bool {
	return l.paired != nil && !l.paired.Probing
}

// closePairing stops what pairing runs when the loop ends.
func (l *Loop) closePairing() {
	if l.pairing == nil {
		return
	}
	l.closeHandoff()
	l.pairing.Close()
}
