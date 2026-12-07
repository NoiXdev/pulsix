package personalnotify

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/notifyprefs"
)

// newTracedWorld is newWorld on a database whose statements a
// testdb.QueryFailer can fail one at a time.
func newTracedWorld(t *testing.T, slug string, failer *testdb.QueryFailer) *world {
	f := fixture{t, testdb.OpenTraced(t, failer)}
	w := &world{fixture: f, groups: groupsFake{}}
	w.org = f.org(slug)
	w.host = f.host(w.org, f.zone(w.org), "web-1")
	w.viewer, w.operator = f.user(slug+"-viewer@example.test"), f.user(slug+"-op@example.test")
	f.member(w.org, w.viewer, "viewer")
	f.member(w.org, w.operator, "operator")
	w.clock = time.Now()
	w.notifier = NewNotifier(f.d, alerts.NewSQLStore(f.d), w.groups, func() time.Time { return w.clock }, nil, nil)
	w.prefs = notifyprefs.NewService(notifyprefs.NewSQLStore(f.d), notifyprefs.KindInApp)
	w.inbox = NewInbox(NewSQLStore(f.d), nil)
	return w
}

// TestPassNamesTheFailingStep: each statement of a pass that announces a
// critical alert fails in turn (testdb.QueryFailer). The pass answers
// behind that statement's wrap text and its transaction rolls back: no
// item is written, and the next, healthy pass announces the alert once.
func TestPassNamesTheFailingStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	w := newTracedWorld(t, "pass-steps", failer)
	crit := w.alert("crit")
	w.event(crit, "opened")

	for _, c := range []struct{ query, want string }{
		{"ExpirePersonalAlertHeld", "expire held announcements: "},
		{"UndecidedPersonalAlertEvents", "read alert events: "},
		{"HeldPersonalAlertEvents", "read held announcements: "},
		{"ListPersonalAlertAnnounced", "read announced alerts: "},
		{"RecordPersonalAlertState", "record alert event "},
		{"InsertPersonalAlertAnnounced", "record the announcement of alert "},
		{"GetPersonalDevicesAnnounced", "read the last device notice: "},
		{"DequeuePersonalNotices", "take queued notices: "},
		{"ListPersonalNotifyRecipients", "read members: "},
		{"InsertPersonalAlertTold", "record who was told about alert "},
		{"SetPersonalNotifyBacklog", "record the backlog: "},
	} {
		t.Run(c.query, func(t *testing.T) {
			failer.Fail(c.query, 1)
			defer failer.Reset()
			err := w.notifier.Pass(context.Background(), w.org)
			if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
			if n := w.items(w.viewer, notifyprefs.EventAlertCritical); n != 0 {
				t.Fatalf("a failed pass wrote %d items", n)
			}
		})
	}

	if err := w.notifier.Pass(context.Background(), w.org); err != nil {
		t.Fatal(err)
	}
	if n := w.items(w.viewer, notifyprefs.EventAlertCritical); n != 1 {
		t.Fatalf("after the failures the alert made %d items, want 1", n)
	}
}

// TestTickNamesTheFailingStep: the tick's own reads and its cursor write
// fail named; a pass that fails leaves its organization a candidate.
func TestTickNamesTheFailingStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	w := newTracedWorld(t, "tick-steps", failer)
	crit := w.alert("crit")
	w.event(crit, "opened")
	for _, c := range []struct{ query, want string }{
		{"GetPersonalNotifyCursor", "read the personal notification cursor: "},
		{"PersonalNotifyCandidates", "list personal notification candidates: "},
		{"PersonalNotifyHeldOrgs", "list organizations with held announcements: "},
		{"AdvancePersonalNotifyCursor", "advance the personal notification cursor: "},
	} {
		t.Run(c.query, func(t *testing.T) {
			failer.Fail(c.query, 1)
			defer failer.Reset()
			err := w.notifier.Tick(context.Background())
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}
}
