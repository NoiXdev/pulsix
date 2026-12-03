package statussubs

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/mail"
	"github.com/noixdev/pulsix/internal/maintenance"
	"github.com/noixdev/pulsix/internal/notify"
	"github.com/noixdev/pulsix/internal/statuspages"
)

// outcome is what the dispatcher recorded for one mail.
type outcome struct {
	kind   string // complete, retry, end
	status string
	text   string
}

// scriptedDispatchStore serves one claimed batch and records outcomes.
type scriptedDispatchStore struct {
	mu          sync.Mutex
	batch       []ClaimedMail
	claimed     bool
	claimErr    error
	stuck       int64
	stuckErr    error
	mc          MailContext
	mcErr       error
	mcPanic     bool
	inc         IncidentRow
	incErr      error
	ups         []mailUpdate
	upsErr      error
	rekeyErr    error
	recordErr   error
	outcomes    []outcome
	rekeyed     int
	claimCalled int
}

func (s *scriptedDispatchStore) Claim(context.Context, time.Duration, int) ([]ClaimedMail, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.claimCalled++
	if s.claimErr != nil {
		return nil, s.claimErr
	}
	if s.claimed {
		return nil, nil
	}
	s.claimed = true
	return s.batch, nil
}

func (s *scriptedDispatchStore) MailContext(context.Context, uuid.UUID, uuid.UUID) (MailContext, error) {
	if s.mcPanic {
		panic("mail context exploded")
	}
	return s.mc, s.mcErr
}

func (s *scriptedDispatchStore) Incident(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (IncidentRow, error) {
	return s.inc, s.incErr
}

func (s *scriptedDispatchStore) Rekey(context.Context, uuid.UUID, uuid.UUID, []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rekeyed++
	return s.rekeyErr
}

func (s *scriptedDispatchStore) IncidentUpdates(context.Context, uuid.UUID, uuid.UUID, []uuid.UUID, int) ([]mailUpdate, error) {
	return s.ups, s.upsErr
}

func (s *scriptedDispatchStore) record(o outcome) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outcomes = append(s.outcomes, o)
	return s.recordErr
}

func (s *scriptedDispatchStore) Complete(context.Context, ClaimedMail) error {
	return s.record(outcome{kind: "complete"})
}

func (s *scriptedDispatchStore) Retry(_ context.Context, _ ClaimedMail, _ time.Duration, errText string) error {
	return s.record(outcome{kind: "retry", text: errText})
}

func (s *scriptedDispatchStore) End(_ context.Context, _ ClaimedMail, status, errText string) error {
	return s.record(outcome{kind: "end", status: status, text: errText})
}

func (s *scriptedDispatchStore) FailStuck(context.Context) (int64, error) { return s.stuck, s.stuckErr }

type scriptedAnnouncements struct {
	list []maintenance.Announcement
	err  error
}

func (a scriptedAnnouncements) Announcements(context.Context, uuid.UUID, uuid.UUID) ([]maintenance.Announcement, error) {
	return a.list, a.err
}

// errSender fails every send with err; cancel, when set, ends the tick's
// context first, the way a shutdown mid-send does.
type errSender struct {
	err    error
	cancel context.CancelFunc
	sends  int
}

func (e *errSender) SendWithHeaders(context.Context, string, string, string, []mail.Header) error {
	e.sends++
	if e.cancel != nil {
		e.cancel()
	}
	return e.err
}

func TestDispatcherDeliverOutcomes(t *testing.T) {
	keys := DeriveKeys([32]byte{7})
	sub := uuid.New()
	goodHash, _ := HashToken(keys.UnsubscribeToken(sub))
	now := time.Now()
	confirmed := MailContext{Email: "reader@example.test", PageName: "Acme", Slug: "acme", Language: "en", Timezone: "Europe/Berlin", Published: true, Enabled: true, ConfirmedAt: &now, UnsubscribeHash: goodHash}
	unconfirmed := confirmed
	unconfirmed.ConfirmedAt = nil
	badZone := unconfirmed
	badZone.Timezone = "Nowhere/Atlantis"
	staleHash := confirmed
	staleHash.UnsubscribeHash = []byte("old")
	addr := statuspages.Addresses{Domain: "status.example.test"}
	window := uuid.New()
	longErr := strings.Repeat("x", maxMailError+20)

	tests := []struct {
		name     string
		mail     ClaimedMail
		store    *scriptedDispatchStore
		ann      scriptedAnnouncements
		addr     *statuspages.Addresses
		sendErr  error
		want     outcome
		wantNone bool
		wantLog  string
	}{
		{name: "subscriber context unreadable is retried", mail: ClaimedMail{Kind: KindConfirm}, store: &scriptedDispatchStore{mcErr: errors.New("db down")}, want: outcome{kind: "retry", text: "db down"}},
		{name: "no public address is skipped", mail: ClaimedMail{Kind: KindConfirm}, store: &scriptedDispatchStore{mc: unconfirmed}, addr: &statuspages.Addresses{}, want: outcome{kind: "end", status: mailSkipped, text: "status pages have no public address"}},
		{name: "an unknown zone still sends the confirmation", mail: ClaimedMail{Kind: KindConfirm}, store: &scriptedDispatchStore{mc: badZone}, want: outcome{kind: "complete"}},
		{name: "confirmation of a confirmed address is skipped", mail: ClaimedMail{Kind: KindConfirm}, store: &scriptedDispatchStore{mc: confirmed}, want: outcome{kind: "end", status: mailSkipped, text: "the address is confirmed already"}},
		{name: "news for an unconfirmed address is skipped", mail: ClaimedMail{Kind: KindIncident}, store: &scriptedDispatchStore{mc: unconfirmed}, want: outcome{kind: "end", status: mailSkipped, text: "the address is not confirmed"}},
		{name: "a failed rekey is retried", mail: ClaimedMail{Kind: KindIncident}, store: &scriptedDispatchStore{mc: staleHash, rekeyErr: errors.New("rekey failed")}, want: outcome{kind: "retry", text: "rekey failed"}},
		{name: "an unknown kind is skipped", mail: ClaimedMail{Kind: "carrier-pigeon"}, store: &scriptedDispatchStore{mc: confirmed}, want: outcome{kind: "end", status: mailSkipped, text: "unknown kind"}},
		{name: "a gone incident is skipped", mail: ClaimedMail{Kind: KindIncident}, store: &scriptedDispatchStore{mc: confirmed, incErr: ErrNotFound}, want: outcome{kind: "end", status: mailSkipped, text: "the incident is gone"}},
		{name: "an unreadable incident is retried", mail: ClaimedMail{Kind: KindIncident}, store: &scriptedDispatchStore{mc: confirmed, incErr: errors.New("incident read failed")}, want: outcome{kind: "retry", text: "incident read failed"}},
		{name: "unreadable updates are retried", mail: ClaimedMail{Kind: KindIncident}, store: &scriptedDispatchStore{mc: confirmed, inc: IncidentRow{OnPage: true}, upsErr: errors.New("updates read failed")}, want: outcome{kind: "retry", text: "updates read failed"}},
		{name: "gone updates are skipped", mail: ClaimedMail{Kind: KindIncident}, store: &scriptedDispatchStore{mc: confirmed, inc: IncidentRow{OnPage: true}}, want: outcome{kind: "end", status: mailSkipped, text: "the updates are gone"}},
		{name: "unreadable announcements are retried", mail: ClaimedMail{Kind: KindMaintenance, RefID: window}, store: &scriptedDispatchStore{mc: confirmed}, ann: scriptedAnnouncements{err: errors.New("windows read failed")}, want: outcome{kind: "retry", text: "windows read failed"}},
		{name: "an announced window is sent", mail: ClaimedMail{Kind: KindMaintenance, RefID: window, What: "announced"}, store: &scriptedDispatchStore{mc: confirmed}, ann: scriptedAnnouncements{list: []maintenance.Announcement{{WindowID: window, Title: "DB upgrade"}}}, want: outcome{kind: "complete"}},
		{name: "a long send error is cut short", mail: ClaimedMail{Kind: KindConfirm}, store: &scriptedDispatchStore{mc: unconfirmed}, sendErr: errors.New(longErr), want: outcome{kind: "retry", text: strings.Repeat("x", maxMailError) + "…"}},
		{name: "the last attempt fails the mail", mail: ClaimedMail{Kind: KindConfirm, Attempts: notify.MaxAttempts}, store: &scriptedDispatchStore{mc: unconfirmed}, sendErr: errors.New("mailbox full"), want: outcome{kind: "end", status: mailFailed, text: "mailbox full"}},
		{name: "a failed record is logged", mail: ClaimedMail{Kind: KindConfirm}, store: &scriptedDispatchStore{mc: unconfirmed, recordErr: errors.New("write failed")}, want: outcome{kind: "complete"}, wantLog: "record a status subscription mail"},
		{name: "a panic is logged and left to the lease", mail: ClaimedMail{Kind: KindConfirm}, store: &scriptedDispatchStore{mcPanic: true}, wantNone: true, wantLog: "status subscription mail panicked"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logged bytes.Buffer
			a := addr
			if tt.addr != nil {
				a = *tt.addr
			}
			tt.mail.SubscriberID = sub
			tt.store.batch = []ClaimedMail{tt.mail}
			d := NewDispatcher(tt.store, tt.ann, &errSender{err: tt.sendErr}, keys, a, slog.New(slog.NewTextHandler(&logged, nil)))
			n, err := d.Tick(bg)
			if err != nil || n != 1 {
				t.Fatalf("Tick() = %d, %v; want one mail handled", n, err)
			}
			switch {
			case tt.wantNone && len(tt.store.outcomes) != 0:
				t.Fatalf("outcomes = %+v, want none", tt.store.outcomes)
			case !tt.wantNone && (len(tt.store.outcomes) != 1 || tt.store.outcomes[0] != tt.want):
				t.Fatalf("outcomes = %+v, want [%+v]", tt.store.outcomes, tt.want)
			}
			if tt.wantLog != "" && !strings.Contains(logged.String(), tt.wantLog) {
				t.Fatalf("log = %q, want %q", logged.String(), tt.wantLog)
			}
		})
	}
}

// TestDispatcherLeavesMailsToTheLeaseOnShutdown: a mail whose reads or
// send the shutdown cut short records nothing, so its lease brings it
// back on another manager.
func TestDispatcherLeavesMailsToTheLeaseOnShutdown(t *testing.T) {
	keys := DeriveKeys([32]byte{7})
	addr := statuspages.Addresses{Domain: "status.example.test"}
	page := MailContext{Email: "reader@example.test", Slug: "acme", Timezone: "UTC", Published: true, Enabled: true}

	t.Run("context read", func(t *testing.T) {
		ctx, cancel := context.WithCancel(bg)
		cancel()
		st := &scriptedDispatchStore{batch: []ClaimedMail{{Kind: KindConfirm}}, mcErr: context.Canceled}
		NewDispatcher(st, nil, &errSender{}, keys, addr, nil).deliver(ctx, st.batch[0])
		if len(st.outcomes) != 0 {
			t.Fatalf("outcomes = %+v, want none", st.outcomes)
		}
	})
	t.Run("compose", func(t *testing.T) {
		ctx, cancel := context.WithCancel(bg)
		cancel()
		confirmed := page
		now := time.Now()
		confirmed.ConfirmedAt = &now
		st := &scriptedDispatchStore{mc: confirmed, rekeyErr: context.Canceled}
		NewDispatcher(st, nil, &errSender{}, keys, addr, nil).deliver(ctx, ClaimedMail{Kind: KindIncident, SubscriberID: uuid.New()})
		if len(st.outcomes) != 0 || st.rekeyed != 1 {
			t.Fatalf("outcomes = %+v, rekeys = %d; want none recorded after one rekey attempt", st.outcomes, st.rekeyed)
		}
	})
	t.Run("send", func(t *testing.T) {
		ctx, cancel := context.WithCancel(bg)
		defer cancel()
		var logged bytes.Buffer
		st := &scriptedDispatchStore{mc: page}
		sender := &errSender{err: errors.New("connection reset"), cancel: cancel}
		NewDispatcher(st, nil, sender, keys, addr, slog.New(slog.NewTextHandler(&logged, nil))).deliver(ctx, ClaimedMail{Kind: KindConfirm, SubscriberID: uuid.New()})
		if sender.sends != 1 || len(st.outcomes) != 0 {
			t.Fatalf("sends = %d, outcomes = %+v; want one send and nothing recorded", sender.sends, st.outcomes)
		}
		if !strings.Contains(logged.String(), "interrupted by shutdown") {
			t.Fatalf("log = %q, want the shutdown note", logged.String())
		}
	})
}

func TestDispatcherTickHousekeeping(t *testing.T) {
	t.Run("stuck rows ended are reported", func(t *testing.T) {
		var logged bytes.Buffer
		st := &scriptedDispatchStore{stuck: 3}
		if _, err := NewDispatcher(st, nil, nil, Keys{}, statuspages.Addresses{}, slog.New(slog.NewTextHandler(&logged, nil))).Tick(bg); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(logged.String(), "exhausted the claim backstop") || !strings.Contains(logged.String(), "count=3") {
			t.Fatalf("log = %q, want the backstop warning with the count", logged.String())
		}
	})
	t.Run("a failed backstop does not stop the sends", func(t *testing.T) {
		var logged bytes.Buffer
		st := &scriptedDispatchStore{stuckErr: errors.New("backstop failed")}
		if _, err := NewDispatcher(st, nil, nil, Keys{}, statuspages.Addresses{}, slog.New(slog.NewTextHandler(&logged, nil))).Tick(bg); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(logged.String(), "fail stuck status subscription mails") || st.claimCalled != 1 {
			t.Fatalf("log = %q, claims = %d; want the failure logged and the claim still run", logged.String(), st.claimCalled)
		}
	})
	t.Run("a failed claim ends the tick", func(t *testing.T) {
		st := &scriptedDispatchStore{claimErr: errors.New("claim failed")}
		if _, err := NewDispatcher(st, nil, nil, Keys{}, statuspages.Addresses{}, nil).Tick(bg); err == nil || !strings.Contains(err.Error(), "claim failed") {
			t.Fatalf("Tick() error = %v, want the claim failure", err)
		}
	})
}

// panickyClaims panics on its first claim and counts every one.
type panickyClaims struct {
	scriptedDispatchStore
}

func (p *panickyClaims) Claim(context.Context, time.Duration, int) ([]ClaimedMail, error) {
	p.mu.Lock()
	p.claimCalled++
	first := p.claimCalled == 1
	p.mu.Unlock()
	if first {
		panic("claim exploded")
	}
	return nil, errors.New("claim failed")
}

func (p *panickyClaims) calls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.claimCalled
}

// TestDispatcherRunSurvivesAPanicAndLogsFailures: the loop keeps ticking
// past a panicking tick and logs a failing one.
func TestDispatcherRunSurvivesAPanicAndLogsFailures(t *testing.T) {
	st := &panickyClaims{}
	var mu sync.Mutex
	var logged bytes.Buffer
	log := slog.New(slog.NewTextHandler(&lockedWriter{mu: &mu, w: &logged}, nil))
	ctx, cancel := context.WithCancel(bg)
	done := make(chan struct{})
	go func() {
		NewDispatcher(st, nil, nil, Keys{}, statuspages.Addresses{}, log).Run(ctx, time.Millisecond)
		close(done)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for st.calls() < 2 {
		if time.Now().After(deadline) {
			t.Fatal("Run ticked fewer than twice in 10s")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	for _, want := range []string{"status subscription mail tick panicked", "status subscription mail dispatch", "claim failed"} {
		if !strings.Contains(logged.String(), want) {
			t.Fatalf("log = %q, want %q", logged.String(), want)
		}
	}
}

type lockedWriter struct {
	mu *sync.Mutex
	w  *bytes.Buffer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}
