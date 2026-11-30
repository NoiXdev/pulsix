package personalnotify

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/notify"
	"github.com/noixdev/pulsix/internal/notifyprefs"
	"github.com/noixdev/pulsix/internal/tenancy"
	"github.com/noixdev/pulsix/internal/webpush"
)

// The dispatchers' loops and failure branches against in-memory stores:
// the SQL tests (mail_dispatch_sql_test.go, push_dispatch_sql_test.go)
// cover the outcomes a working database and sender produce.

var errDown = errors.New("down")

// outcomes records what a dispatcher wrote back for its rows: "complete",
// "retry" or "end:<status>", with the error text stored alongside.
type outcomes struct {
	mu       sync.Mutex
	got      []string
	errTexts []string
	failRec  bool // recording itself fails
}

func (o *outcomes) add(outcome, errText string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.got = append(o.got, outcome)
	o.errTexts = append(o.errTexts, errText)
	if o.failRec {
		return errDown
	}
	return nil
}

func (o *outcomes) list() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.got)
}

// recipientFake answers Recipient and Wants: err fails the lookup, a nil
// err an active owner.
type recipientFake struct {
	recipientErr, wantsErr error
}

func (r recipientFake) recipient() (mailRecipient, error) {
	return mailRecipient{email: "ops@example.test", active: true, orgName: "Acme", orgSlug: "acme", role: tenancy.RoleOwner}, r.recipientErr
}

func (r recipientFake) Wants(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, notifyprefs.Event) (bool, error) {
	return r.wantsErr == nil, r.wantsErr
}

// mailStoreFake is a MailStore: Claim answers from claim, the rest record
// into outcomes.
type mailStoreFake struct {
	*outcomes
	recipientFake
	claim     func() ([]claimedMail, error)
	stuckErr  error
	claimRuns int
}

func (s *mailStoreFake) Claim(context.Context, time.Duration, int) ([]claimedMail, error) {
	s.claimRuns++
	return s.claim()
}

func (s *mailStoreFake) Recipient(context.Context, uuid.UUID, uuid.UUID) (mailRecipient, error) {
	return s.recipient()
}

func (s *mailStoreFake) Complete(context.Context, claimedMail, string) error {
	return s.add("complete", "")
}

func (s *mailStoreFake) Retry(_ context.Context, _ claimedMail, _ time.Duration, errText, _ string) error {
	return s.add("retry", errText)
}

func (s *mailStoreFake) End(_ context.Context, _ claimedMail, status, errText, _ string) error {
	return s.add("end:"+status, errText)
}

func (s *mailStoreFake) FailStuck(context.Context) (int64, error) { return 0, s.stuckErr }

// pushStoreFake is the PushStore twin of mailStoreFake.
type pushStoreFake struct {
	*outcomes
	recipientFake
	claim    func() ([]claimedPush, error)
	stuckErr error
}

func (s *pushStoreFake) Claim(context.Context, time.Duration, int) ([]claimedPush, error) {
	return s.claim()
}

func (s *pushStoreFake) Recipient(context.Context, uuid.UUID, uuid.UUID) (mailRecipient, error) {
	return s.recipient()
}

func (s *pushStoreFake) Complete(context.Context, claimedPush, string) error {
	return s.add("complete", "")
}

func (s *pushStoreFake) Retry(_ context.Context, _ claimedPush, _ time.Duration, errText, _ string) error {
	return s.add("retry", errText)
}

func (s *pushStoreFake) End(_ context.Context, _ claimedPush, status, errText, _ string) error {
	return s.add("end:"+status, errText)
}

func (s *pushStoreFake) FailStuck(context.Context) (int64, error) { return 0, s.stuckErr }

// sendFunc is a MailSender and a PushSender.
type sendFunc func(ctx context.Context) error

func (f sendFunc) Send(ctx context.Context, _, _, _ string) error { return f(ctx) }

type pushSendFunc func(ctx context.Context) error

func (f pushSendFunc) Send(ctx context.Context, _ uuid.UUID, _ webpush.Subscription, _ webpush.Message) error {
	return f(ctx)
}

// msgLog is a slog handler keeping each record's message.
type msgLog struct {
	mu   sync.Mutex
	msgs []string
}

func (l *msgLog) Enabled(context.Context, slog.Level) bool { return true }
func (l *msgLog) WithAttrs([]slog.Attr) slog.Handler       { return l }
func (l *msgLog) WithGroup(string) slog.Handler            { return l }
func (l *msgLog) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.msgs = append(l.msgs, r.Message)
	return nil
}

func (l *msgLog) has(msg string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Contains(l.msgs, msg)
}

// deliverCase is one failure a delivery meets and what it must record.
type deliverCase struct {
	name     string
	who      recipientFake
	attempts int
	send     func(ctx context.Context, cancel context.CancelFunc) error
	failRec  bool
	want     []string // outcomes, in order
	wantLog  string   // a message the dispatcher must log ("" for none)
}

func sendOK(context.Context, context.CancelFunc) error { return nil }

// deliverCases are shared by the mail and the push dispatcher: their
// delivery rules are the same (4.44c R8). prefix is "mail" or "push", as
// in the dispatchers' log messages.
func deliverCases(prefix string) []deliverCase {
	return []deliverCase{
		{name: "the recipient lookup fails: retried", who: recipientFake{recipientErr: errDown}, send: sendOK, want: []string{"retry"}},
		{name: "the recipient lookup fails at the attempts cap: failed", who: recipientFake{recipientErr: errDown}, attempts: notify.MaxAttempts, send: sendOK, want: []string{"end:failed"}},
		{name: "the preference lookup fails: retried", who: recipientFake{wantsErr: errDown}, send: sendOK, want: []string{"retry"}},
		{name: "a send the shutdown cut short records nothing", send: func(_ context.Context, cancel context.CancelFunc) error {
			cancel()
			return errDown
		}, want: nil, wantLog: "personal " + prefix + " interrupted by shutdown; leaving it to its lease"},
		{name: "a panic is logged and left to the lease", send: func(context.Context, context.CancelFunc) error {
			panic("sender bug")
		}, want: nil, wantLog: "personal " + prefix + " panicked"},
		{name: "a failing record is logged", send: sendOK, failRec: true, want: []string{"complete"}, wantLog: "record a personal " + prefix},
	}
}

func TestMailDispatcherDeliveryFailures(t *testing.T) {
	for _, tc := range deliverCases("mail") {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			out := &outcomes{failRec: tc.failRec}
			store := &mailStoreFake{outcomes: out, recipientFake: tc.who}
			log := &msgLog{}
			d := NewMailDispatcher(store, tc.who, sendFunc(func(ctx context.Context) error { return tc.send(ctx, cancel) }), "https://pulsix.example.test", slog.New(log))
			d.deliver(ctx, claimedMail{id: uuid.Must(uuid.NewV7()), attempts: tc.attempts, content: mailContent{Event: notifyprefs.EventRunFailed}})
			if got := out.list(); !slices.Equal(got, tc.want) {
				t.Fatalf("recorded %v, want %v", got, tc.want)
			}
			if tc.wantLog != "" && !log.has(tc.wantLog) {
				t.Fatalf("logs %v, want %q", log.msgs, tc.wantLog)
			}
		})
	}
}

func TestPushDispatcherDeliveryFailures(t *testing.T) {
	for _, tc := range deliverCases("push") {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			out := &outcomes{failRec: tc.failRec}
			store := &pushStoreFake{outcomes: out, recipientFake: tc.who}
			log := &msgLog{}
			d := NewPushDispatcher(store, tc.who, pushSendFunc(func(ctx context.Context) error { return tc.send(ctx, cancel) }), "https://pulsix.example.test", slog.New(log))
			d.deliver(ctx, claimedPush{id: uuid.Must(uuid.NewV7()), attempts: tc.attempts, content: mailContent{Event: notifyprefs.EventRunFailed}})
			if got := out.list(); !slices.Equal(got, tc.want) {
				t.Fatalf("recorded %v, want %v", got, tc.want)
			}
			if tc.wantLog != "" && !log.has(tc.wantLog) {
				t.Fatalf("logs %v, want %q", log.msgs, tc.wantLog)
			}
		})
	}
}

// TestMailErrorTextIsBounded: a long send error is stored cut to
// maxMailError runes and marked; a short one as it is.
func TestMailErrorTextIsBounded(t *testing.T) {
	long := errors.New(strings.Repeat("ü", maxMailError+20))
	got := []rune(mailErrorText(long))
	if len(got) != maxMailError+1 || got[maxMailError] != '…' {
		t.Fatalf("cut to %d runes ending %q", len(got), got[len(got)-1])
	}
	if got := mailErrorText(errDown); got != "down" {
		t.Fatalf("short error = %q", got)
	}
}

// TestDispatchersRunPastAPanicAndAFailure: each dispatcher's loop ticks
// every interval; a failing stuck-row sweep is logged and the claim still
// runs, a panicking or failing tick is logged and the next one runs, and
// the loop returns once its context ends.
func TestDispatchersRunPastAPanicAndAFailure(t *testing.T) {
	type loop struct {
		prefix, stuck string
		start         func(claim func() error, log *slog.Logger) func(ctx context.Context, interval time.Duration)
	}
	for _, l := range []loop{
		{"mail", "fail stuck personal mails", func(claim func() error, log *slog.Logger) func(context.Context, time.Duration) {
			store := &mailStoreFake{outcomes: &outcomes{}, stuckErr: errDown, claim: func() ([]claimedMail, error) { return nil, claim() }}
			return NewMailDispatcher(store, recipientFake{}, nil, "", log).Run
		}},
		{"push", "fail stuck personal pushes", func(claim func() error, log *slog.Logger) func(context.Context, time.Duration) {
			store := &pushStoreFake{outcomes: &outcomes{}, stuckErr: errDown, claim: func() ([]claimedPush, error) { return nil, claim() }}
			return NewPushDispatcher(store, recipientFake{}, nil, "", log).Run
		}},
	} {
		t.Run(l.prefix, func(t *testing.T) {
			ticks := make(chan int, 8)
			calls := 0
			claim := func() error {
				calls++
				ticks <- calls
				switch calls {
				case 1:
					panic("claim bug")
				case 2:
					return errDown
				}
				return nil
			}
			log := &msgLog{}
			run := l.start(claim, slog.New(log))
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { defer close(done); run(ctx, time.Millisecond) }()
			for want := 1; want <= 3; want++ {
				select {
				case got := <-ticks:
					if got != want {
						t.Fatalf("tick %d, want %d", got, want)
					}
				case <-time.After(10 * time.Second):
					t.Fatalf("tick %d never came", want)
				}
			}
			cancel()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("Run did not return after cancel")
			}
			for _, msg := range []string{
				l.stuck,
				"personal " + l.prefix + " tick panicked",
				"personal " + l.prefix + " dispatch failed",
			} {
				if !log.has(msg) {
					t.Errorf("logs %v, want %q", log.msgs, msg)
				}
			}
		})
	}
}

// TestDispatchersDefaultTheirInterval: a zero interval takes the default
// rather than a ticker that cannot be built; a cancelled context returns
// before the first tick.
func TestDispatchersDefaultTheirInterval(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	mails := &mailStoreFake{outcomes: &outcomes{}, claim: func() ([]claimedMail, error) { return nil, nil }}
	NewMailDispatcher(mails, recipientFake{}, nil, "", nil).Run(ctx, 0)
	pushes := &pushStoreFake{outcomes: &outcomes{}, claim: func() ([]claimedPush, error) {
		t.Error("claimed after cancel")
		return nil, nil
	}}
	NewPushDispatcher(pushes, recipientFake{}, nil, "", nil).Run(ctx, 0)
	if mails.claimRuns != 0 {
		t.Fatalf("mail claims after cancel: %d", mails.claimRuns)
	}
}
