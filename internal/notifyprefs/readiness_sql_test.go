package notifyprefs_test

import (
	"context"
	"errors"
	"testing"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/notifyprefs"
)

// readyFake answers whether a kind can deliver.
type readyFake struct {
	ok  bool
	err error
}

func (r *readyFake) Ready(context.Context) (bool, error) { return r.ok, r.err }

// TestAKindThatIsNotReadyIsShownButCannotBeTurnedOn: the e-mail column is
// offered with ready=false while the installation's mail is not set up;
// a person cannot turn a cell on then, but can still turn it off or back
// to inherit (backlog 4.44b, R6). Once mail is set up, on is taken.
func TestAKindThatIsNotReadyIsShownButCannotBeTurnedOn(t *testing.T) {
	d := testdb.Open(t)
	f := fixture{t, d}
	ready := &readyFake{}
	svc := notifyprefs.NewService(notifyprefs.NewSQLStore(d), notifyprefs.KindInApp, notifyprefs.KindEmail)
	svc.SetReadiness(notifyprefs.KindEmail, ready)
	org := f.org("ready")
	alice := f.user("alice@example.test")
	f.member(org, alice, "operator")

	doc, err := svc.Document(bg, alice)
	if err != nil {
		t.Fatal(err)
	}
	got := map[notifyprefs.Kind]notifyprefs.KindInfo{}
	for _, k := range doc.Kinds {
		got[k.Kind] = k
	}
	if k := got[notifyprefs.KindEmail]; !k.Available || k.Ready {
		t.Fatalf("e-mail kind = %+v, want available and not ready", k)
	}
	if k := got[notifyprefs.KindInApp]; !k.Available || !k.Ready {
		t.Fatalf("in-app kind = %+v, want available and ready", k)
	}
	crit := notifyprefs.Cell{Event: notifyprefs.EventAlertCritical, Kind: notifyprefs.KindEmail}
	person := notifyprefs.Scope{Layer: notifyprefs.LayerUser}
	if err := svc.SetCell(bg, alice, person, crit, notifyprefs.ValueOn); !errors.Is(err, notifyprefs.ErrNotReady) {
		t.Fatalf("on while not ready: err = %v, want ErrNotReady", err)
	}
	for _, v := range []notifyprefs.Value{notifyprefs.ValueOff, notifyprefs.ValueInherit} {
		if err := svc.SetCell(bg, alice, person, crit, v); err != nil {
			t.Fatalf("%s while not ready: %v", v, err)
		}
	}
	ready.ok = true
	if err := svc.SetCell(bg, alice, person, crit, notifyprefs.ValueOn); err != nil {
		t.Fatalf("on once ready: %v", err)
	}
	// Unreadable mail settings do not take the page down (fix round 1,
	// F4): the kind reads as not ready, and on is refused.
	ready.err = errors.New("settings unreadable")
	doc, err = svc.Document(bg, alice)
	if err != nil {
		t.Fatalf("an unreadable readiness fails the document: %v", err)
	}
	for _, k := range doc.Kinds {
		if k.Kind == notifyprefs.KindEmail && k.Ready {
			t.Fatal("e-mail ready with unreadable settings")
		}
	}
	if err := svc.SetCell(bg, alice, person, crit, notifyprefs.ValueOn); err == nil {
		t.Fatal("on taken with unreadable settings")
	}
}

// TestEmailIsOffByDefault: nobody gets e-mail without choosing it (spec
// "Defaults after the upgrade"; 4.44b R10): with the installation seeded,
// every e-mail cell is off for a fresh member.
func TestEmailIsOffByDefault(t *testing.T) {
	d := testdb.Open(t)
	f := fixture{t, d}
	svc := notifyprefs.NewService(notifyprefs.NewSQLStore(d), notifyprefs.KindInApp, notifyprefs.KindEmail)
	if err := svc.SeedInstallation(bg); err != nil {
		t.Fatal(err)
	}
	org := f.org("defaults")
	alice := f.user("alice@example.test")
	f.member(org, alice, "owner")
	doc, err := svc.Document(bg, alice)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range doc.Orgs[0].Scope.Cells {
		if c.Cell.Kind == notifyprefs.KindEmail && c.Effective {
			t.Fatalf("e-mail cell %s is on by default (source %s)", c.Cell.Event, c.Source.Layer)
		}
	}
}
