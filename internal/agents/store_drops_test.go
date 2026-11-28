package agents_test

import (
	"math"
	"strconv"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/agents"
	"github.com/noixdev/pulsix/internal/db"
)

// TestHeartbeatStoresResultDrops: the heartbeat stores the agent's result
// drops (backlog 3.27). The totals are replaced as sent and are unknown
// (nil) from a heartbeat without a report, never zero; the latest check
// loss is replaced only by a heartbeat that carries one, so it outlives
// the agent's restart. Times are stored to the microsecond (Postgres),
// so the comparisons truncate. A renewal keeps both, a re-enrollment
// resets both.
func TestHeartbeatStoresResultDrops(t *testing.T) {
	svc, _, d, org, zone := newAgentWorld(t, "agent-result-drops")
	h := createHost(t, d, org, zone, "web-drops")
	if err := svc.Register(ctx, registrationOf(org, h.ID, "agent-d", "v1", "9801")); err != nil {
		t.Fatal(err)
	}
	scoped := db.WithOrgScope(ctx, org)
	read := func() agents.Agent {
		t.Helper()
		a, err := svc.GetByHost(scoped, org, h.ID)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	beat := func(drops *agents.DropsInput) {
		t.Helper()
		if _, err := svc.RecordHeartbeat(ctx, "9801", agents.HeartbeatReport{Version: "v1", Drops: drops}); err != nil {
			t.Fatal(err)
		}
	}
	if a := read(); a.Drops != nil || a.LastCheckLoss != nil {
		t.Fatalf("a registered agent's drops = %+v, %+v; want unknown", a.Drops, a.LastCheckLoss)
	}

	// Nanoseconds in, microseconds stored.
	since := time.Now().Add(-24 * time.Hour).Truncate(time.Second).Add(123456789) // a nanosecond part Postgres cannot keep
	oldest, newest := since.Add(time.Hour), since.Add(time.Hour+20*time.Minute)
	beat(&agents.DropsInput{Since: since, CheckResults: 0, ProbeResults: 0})
	a := read()
	if a.Drops == nil || a.Drops.CheckResults != 0 || a.Drops.ProbeResults != 0 || !a.Drops.Since.Equal(since.Truncate(time.Microsecond)) {
		t.Fatalf("zero report stored as %+v, want zero counts since %v", a.Drops, since)
	}
	if a.LastCheckLoss != nil {
		t.Fatalf("a report without a loss stored one: %+v", a.LastCheckLoss)
	}

	beat(&agents.DropsInput{Since: since, CheckResults: 1200, ProbeResults: 7,
		LastCheckLoss: &agents.LossInput{Count: 1200, Oldest: oldest, Newest: newest}})
	a = read()
	if a.Drops == nil || a.Drops.CheckResults != 1200 || a.Drops.ProbeResults != 7 {
		t.Fatalf("totals = %+v", a.Drops)
	}
	wantLoss := agents.CheckLoss{Count: 1200, Oldest: oldest.Truncate(time.Microsecond), Newest: newest.Truncate(time.Microsecond)}
	assertCheckLoss(t, a.LastCheckLoss, wantLoss)

	// The agent restarts: a later since, totals again from zero, no loss
	// yet in this run — the latest loss stays.
	restarted := since.Add(3 * time.Hour)
	beat(&agents.DropsInput{Since: restarted})
	a = read()
	if a.Drops == nil || a.Drops.CheckResults != 0 || !a.Drops.Since.Equal(restarted.Truncate(time.Microsecond)) {
		t.Fatalf("after a restart totals = %+v", a.Drops)
	}
	assertCheckLoss(t, a.LastCheckLoss, wantLoss)

	// An older agent (a downgrade): totals unknown, the loss stays.
	beat(nil)
	a = read()
	if a.Drops != nil {
		t.Fatalf("a heartbeat without a report stored totals %+v", a.Drops)
	}
	assertCheckLoss(t, a.LastCheckLoss, wantLoss)

	// Renewal keeps them, re-enrollment resets them.
	beat(&agents.DropsInput{Since: restarted, CheckResults: 3})
	if err := svc.Renew(ctx, registrationOf(org, h.ID, "agent-d", "v1", "9802"), "9801"); err != nil {
		t.Fatal(err)
	}
	if a = read(); a.Drops == nil || a.Drops.CheckResults != 3 || a.LastCheckLoss == nil {
		t.Fatalf("after renewal = %+v, %+v", a.Drops, a.LastCheckLoss)
	}
	if err := svc.Register(ctx, registrationOf(org, h.ID, "agent-d", "v1", "9803")); err != nil {
		t.Fatal(err)
	}
	if a = read(); a.Drops != nil || a.LastCheckLoss != nil {
		t.Fatalf("after re-enrollment = %+v, %+v", a.Drops, a.LastCheckLoss)
	}
}

// TestHeartbeatBoundsResultDrops: what the agent sends is held to what
// can be stored and shown. A report without a start, or with one in the
// future, is no report; a loss without a count, without both times, with
// its times reversed or ending in the future is no loss; totals beyond
// int64 are clamped.
func TestHeartbeatBoundsResultDrops(t *testing.T) {
	svc, _, d, org, zone := newAgentWorld(t, "agent-result-drops-bounds")
	h := createHost(t, d, org, zone, "web-drops-bounds")
	if err := svc.Register(ctx, registrationOf(org, h.ID, "agent-b", "v1", "9811")); err != nil {
		t.Fatal(err)
	}
	scoped := db.WithOrgScope(ctx, org)
	since := time.Now().Add(-24 * time.Hour).Truncate(time.Second)
	for i, tc := range []struct {
		name       string
		in         agents.DropsInput
		wantTotals bool
		wantLoss   bool
	}{
		{"no since", agents.DropsInput{CheckResults: 4}, false, false},
		{"loss without a count", agents.DropsInput{Since: since, LastCheckLoss: &agents.LossInput{Oldest: since, Newest: since}}, true, false},
		{"loss without times", agents.DropsInput{Since: since, LastCheckLoss: &agents.LossInput{Count: 2}}, true, false},
		{"loss reversed", agents.DropsInput{Since: since, LastCheckLoss: &agents.LossInput{Count: 2, Oldest: since.Add(time.Minute), Newest: since}}, true, false},
		// The manager's clock bounds the agent's (the check results'
		// plausibility rule): a start or a loss further ahead than
		// checks.MaxFuture is the agent's clock, not a report.
		{"since in the future", agents.DropsInput{Since: time.Now().Add(time.Hour), CheckResults: 4}, false, false},
		{"loss in the future", agents.DropsInput{Since: since, LastCheckLoss: &agents.LossInput{Count: 2, Oldest: since, Newest: time.Now().Add(time.Hour)}}, true, false},
		{"loss just ahead", agents.DropsInput{Since: since, LastCheckLoss: &agents.LossInput{Count: 2, Oldest: since, Newest: time.Now().Add(time.Minute)}}, true, true},
		{"huge totals", agents.DropsInput{Since: since, CheckResults: math.MaxUint64, ProbeResults: math.MaxUint64,
			LastCheckLoss: &agents.LossInput{Count: math.MaxUint64, Oldest: since, Newest: since}}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Each case starts from a fresh registration, so no earlier
			// case's loss is kept.
			serial := "98" + strconv.Itoa(20+i)
			if err := svc.Register(ctx, registrationOf(org, h.ID, "agent-b", "v1", serial)); err != nil {
				t.Fatal(err)
			}
			in := tc.in
			if _, err := svc.RecordHeartbeat(ctx, serial, agents.HeartbeatReport{Version: "v1", Drops: &in}); err != nil {
				t.Fatal(err)
			}
			a, err := svc.GetByHost(scoped, org, h.ID)
			if err != nil {
				t.Fatal(err)
			}
			if (a.Drops != nil) != tc.wantTotals || (a.LastCheckLoss != nil) != tc.wantLoss {
				t.Fatalf("stored %+v, %+v; want totals %v, loss %v", a.Drops, a.LastCheckLoss, tc.wantTotals, tc.wantLoss)
			}
			if tc.name == "huge totals" && (a.Drops.CheckResults != math.MaxInt64 || a.Drops.ProbeResults != math.MaxInt64 || a.LastCheckLoss.Count != math.MaxInt64) {
				t.Fatalf("huge totals stored as %+v, %+v; want clamped", a.Drops, a.LastCheckLoss)
			}
		})
	}
}

func assertCheckLoss(t *testing.T, got *agents.CheckLoss, want agents.CheckLoss) {
	t.Helper()
	if got == nil || got.Count != want.Count || !got.Oldest.Equal(want.Oldest) || !got.Newest.Equal(want.Newest) {
		t.Fatalf("loss = %+v, want %+v", got, want)
	}
}
