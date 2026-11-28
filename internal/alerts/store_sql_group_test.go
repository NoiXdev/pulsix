package alerts_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/maintenance"
)

// fakeMembership is the alerts.GroupMembership double: each host's
// monitoring groups as the selector matches them now, set by the test.
type fakeMembership struct {
	mu     sync.Mutex
	groups map[uuid.UUID][]uuid.UUID
	err    error
	calls  int
}

func (f *fakeMembership) GroupsForHost(_ context.Context, _, host uuid.UUID) ([]uuid.UUID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.groups[host], f.err
}

func (f *fakeMembership) set(host uuid.UUID, groups ...uuid.UUID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.groups[host] = groups
}

// monitoringGroup inserts a monitoring group of the rig's organization.
func (r *clusterRig) monitoringGroup(t *testing.T, name string) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	r.exec(t, `INSERT INTO monitoring_groups (id, org_id, name, selector, priority) VALUES ($1, $2, $3, 'role=db', 0)`, id, r.org, name)
	return id
}

// groupWindow inserts a one-off window on a monitoring group, active over
// [starts, ends).
func (r *clusterRig) groupWindow(t *testing.T, group uuid.UUID, reason string, starts, ends time.Time) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	r.exec(t, `INSERT INTO maintenance_windows (id, org_id, name, target_kind, monitoring_group_id, starts_at, ends_at, reason)
		VALUES ($1, $2, $3, 'monitoring_group', $4, $5, $6, $7)`, id, r.org, "mg"+id.String(), group, starts, ends, reason)
	return id
}

func newGroupStore(r *clusterRig) (*alerts.SQLStore, *fakeMembership) {
	m := &fakeMembership{groups: map[uuid.UUID][]uuid.UUID{}}
	st := alerts.NewSQLStore(r.d)
	st.SetMonitoringGroups(m)
	return st, m
}

// TestWindowsForResolvesAMonitoringGroupBySelectorNow (backlog 4.13): a
// window on a monitoring group covers the hosts in the group when it is
// asked, not the ones that were in it when the window was made: a host
// that joins is covered from its next lookup, one that leaves is not.
func TestWindowsForResolvesAMonitoringGroupBySelectorNow(t *testing.T) {
	r := newClusterRig(t)
	st, m := newGroupStore(r)
	db1, other := r.monitoringGroup(t, "db"), r.monitoringGroup(t, "other")
	win := r.groupWindow(t, db1, "silence", r.now.Add(-time.Hour), r.now.Add(time.Hour))
	m.set(r.hosts["pve1"], db1)
	m.set(r.hosts["pve2"], other)

	if ids := windowIDs(t, st, r.org, alerts.HostTarget(r.hosts["pve1"]), r.now); !ids[win] || len(ids) != 1 {
		t.Fatalf("member's windows = %v, want the group's %s", ids, win)
	}
	if ids := windowIDs(t, st, r.org, alerts.HostTarget(r.hosts["pve2"]), r.now); len(ids) != 0 {
		t.Fatalf("another group's member got windows %v", ids)
	}
	m.set(r.hosts["pve2"], other, db1) // tagged into the group after the window was made
	m.set(r.hosts["pve1"])             // tagged out
	if ids := windowIDs(t, st, r.org, alerts.HostTarget(r.hosts["pve2"]), r.now); !ids[win] {
		t.Fatalf("a host that joined later got windows %v, want %s", ids, win)
	}
	if ids := windowIDs(t, st, r.org, alerts.HostTarget(r.hosts["pve1"]), r.now); len(ids) != 0 {
		t.Fatalf("a host that left still got windows %v", ids)
	}

	// The verdict is the ordinary one: a silence, until the window's end.
	sup := alerts.Mute(alerts.Alert{}, mustWindows(t, st, r.org, alerts.HostTarget(r.hosts["pve2"]), r.now), r.now)
	if !sup.Muted || sup.Reason != alerts.MuteSilence || sup.WindowID == nil || *sup.WindowID != win {
		t.Fatalf("Mute = %+v, want a silence by %s", sup, win)
	}
}

func mustWindows(t *testing.T, st *alerts.SQLStore, org uuid.UUID, target alerts.MuteTarget, now time.Time) []maintenance.Occurrence {
	t.Helper()
	got, err := st.WindowsFor(context.Background(), org, target, now)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// TestWindowsForGuestFollowsItsNodeIntoAMonitoringGroup: a guest's cluster
// alert has no host of its own; the node it runs on now stands in for it,
// as for host and inventory-group windows. A cluster alert with no such
// host is reached by no monitoring-group window.
func TestWindowsForGuestFollowsItsNodeIntoAMonitoringGroup(t *testing.T) {
	r := newClusterRig(t)
	st, m := newGroupStore(r)
	g := r.monitoringGroup(t, "db")
	win := r.groupWindow(t, g, "maintenance", r.now.Add(-time.Hour), r.now.Add(time.Hour))
	m.set(r.hosts["pve2"], g)
	r.exec(t, `INSERT INTO virt_guests (cluster_id, guest_id, org_id, node_host_id, type, name, status, should_run, reported_at)
		VALUES ($1, '100', $2, $3, 'qemu', 'web', 'running', true, now())`, r.cluster, r.org, r.hosts["pve2"])

	guest := alerts.Subject{ClusterID: r.cluster, Scope: alerts.ScopeTuple, CheckKey: alerts.MergedCheckKey, Item: "qemu/100", Metric: "pve.status"}
	if ids := windowIDs(t, st, r.org, guest.MuteTarget(), r.now); !ids[win] || len(ids) != 1 {
		t.Fatalf("guest windows = %v, want its node's group window %s", ids, win)
	}
	calls := m.calls
	quorum := alerts.Subject{ClusterID: r.cluster, Scope: alerts.ScopeTuple, CheckKey: alerts.MergedCheckKey, Item: "cluster", Metric: "pve.quorate"}
	if ids := windowIDs(t, st, r.org, quorum.MuteTarget(), r.now); len(ids) != 0 {
		t.Fatalf("a host-less cluster alert got windows %v", ids)
	}
	if m.calls != calls {
		t.Fatalf("a host-less target asked for membership %d times, want none", m.calls-calls)
	}
}

// TestWindowsForAsksMembershipOnlyForAMonitoringGroupCandidate: the
// common organization without monitoring-group windows pays nothing, and
// several such windows cost one lookup per call.
func TestWindowsForAsksMembershipOnlyForAMonitoringGroupCandidate(t *testing.T) {
	r := newClusterRig(t)
	st, m := newGroupStore(r)
	host := alerts.HostTarget(r.hosts["pve1"])
	r.window(t, "host", r.hosts["pve1"])
	windowIDs(t, st, r.org, host, r.now)
	if m.calls != 0 {
		t.Fatalf("membership asked %d times without a monitoring-group window", m.calls)
	}
	a, b := r.monitoringGroup(t, "a"), r.monitoringGroup(t, "b")
	r.groupWindow(t, a, "silence", r.now.Add(-time.Hour), r.now.Add(time.Hour))
	r.groupWindow(t, b, "silence", r.now.Add(-time.Hour), r.now.Add(time.Hour))
	// One that is over is not a candidate at all.
	ended := r.monitoringGroup(t, "ended")
	r.groupWindow(t, ended, "silence", r.now.Add(-3*time.Hour), r.now.Add(-2*time.Hour))
	m.set(r.hosts["pve1"], a, b, ended)
	if ids := windowIDs(t, st, r.org, host, r.now); len(ids) != 3 {
		t.Fatalf("windows = %v, want the host's and both groups'", ids)
	}
	if m.calls != 1 {
		t.Fatalf("membership asked %d times for one call, want 1", m.calls)
	}
}

// TestWindowsForReturnsAMembershipError: a failed lookup is never read as
// "in no group", which would page through a silence.
func TestWindowsForReturnsAMembershipError(t *testing.T) {
	r := newClusterRig(t)
	st, m := newGroupStore(r)
	win := r.groupWindow(t, r.monitoringGroup(t, "db"), "silence", r.now.Add(-time.Hour), r.now.Add(time.Hour))
	createdAt(t, r.d, win, longAgo)
	m.err = errors.New("resolver down")
	if _, err := st.WindowsFor(context.Background(), r.org, alerts.HostTarget(r.hosts["pve1"]), r.now); err == nil || !strings.Contains(err.Error(), "resolver down") {
		t.Fatalf("WindowsFor = %v, want the membership error", err)
	}
	if _, _, err := st.LatestCoverageEnd(context.Background(), r.org, alerts.HostTarget(r.hosts["pve1"]), r.now, r.now.Add(2*time.Hour)); err == nil {
		t.Fatal("LatestCoverageEnd swallowed the membership error")
	}
}

// TestWindowsForWithoutMembershipSuppressesNothing: a store nobody wired
// the port into cannot tell members apart, so the window mutes nothing and
// says so in the log, naming the window.
func TestWindowsForWithoutMembershipSuppressesNothing(t *testing.T) {
	r := newClusterRig(t)
	st := alerts.NewSQLStore(r.d)
	win := r.groupWindow(t, r.monitoringGroup(t, "db"), "silence", r.now.Add(-time.Hour), r.now.Add(time.Hour))
	logs := &lockedBuffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	if ids := windowIDs(t, st, r.org, alerts.HostTarget(r.hosts["pve1"]), r.now); len(ids) != 0 {
		t.Fatalf("windows = %v, want none", ids)
	}
	if !strings.Contains(logs.String(), win.String()) {
		t.Fatalf("log does not name window %s:\n%s", win, logs.String())
	}
}

// TestLatestCoverageEndSeesAMonitoringGroupWindow: the escalation anchor
// reads the same candidates, filtered by today's membership.
func TestLatestCoverageEndSeesAMonitoringGroupWindow(t *testing.T) {
	r := newClusterRig(t)
	st, m := newGroupStore(r)
	g := r.monitoringGroup(t, "db")
	end := r.now.Add(-10 * time.Minute)
	win := r.groupWindow(t, g, "maintenance", r.now.Add(-time.Hour), end)
	createdAt(t, r.d, win, longAgo)
	host := alerts.HostTarget(r.hosts["pve1"])
	if _, ok, err := st.LatestCoverageEnd(context.Background(), r.org, host, r.now.Add(-time.Hour), r.now); err != nil || ok {
		t.Fatalf("non-member: ok %v, err %v; want no stretch", ok, err)
	}
	m.set(r.hosts["pve1"], g)
	got, ok, err := st.LatestCoverageEnd(context.Background(), r.org, host, r.now.Add(-time.Hour), r.now)
	if err != nil || !ok || !got.Equal(end) {
		t.Fatalf("member: %s, %v, %v; want %s", got, ok, err, end)
	}
}

// recurringGroupWindow inserts a daily window on a monitoring group,
// 02:00 to 03:00 UTC, created long ago.
func (r *clusterRig) recurringGroupWindow(t *testing.T, group uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	r.exec(t, `INSERT INTO maintenance_windows (id, org_id, name, target_kind, monitoring_group_id, cron, duration_seconds, timezone, reason, created_at)
		VALUES ($1, $2, $3, 'monitoring_group', $4, '0 2 * * *', 3600, 'UTC', 'silence', $5)`, id, r.org, "mgr"+id.String(), group, longAgo)
	return id
}

// TestMembershipIsAskedOnlyForAMonitoringGroupWindowInRange (fix round 1,
// finding 4): a recurring monitoring-group window is a candidate on every
// lookup, but membership is asked only when one of its stretches is
// active at the instant (WindowsFor) or ended in the range
// (LatestCoverageEnd) — an organization with a weekly window does not pay
// for it all week.
func TestMembershipIsAskedOnlyForAMonitoringGroupWindowInRange(t *testing.T) {
	r := newClusterRig(t) // r.now is 12:00 UTC
	st, m := newGroupStore(r)
	g := r.monitoringGroup(t, "db")
	win := r.recurringGroupWindow(t, g)
	m.set(r.hosts["pve1"], g)
	host := alerts.HostTarget(r.hosts["pve1"])

	if ids := windowIDs(t, st, r.org, host, r.now); len(ids) != 0 || m.calls != 0 {
		t.Fatalf("at noon: windows %v, membership asked %d times; want none and 0", ids, m.calls)
	}
	if _, ok, err := st.LatestCoverageEnd(context.Background(), r.org, host, r.now.Add(-time.Hour), r.now); err != nil || ok || m.calls != 0 {
		t.Fatalf("noon's last hour: ok %v, err %v, membership asked %d times; want no stretch and 0", ok, err, m.calls)
	}

	at := time.Date(2026, 11, 27, 2, 30, 0, 0, time.UTC)
	if ids := windowIDs(t, st, r.org, host, at); !ids[win] || m.calls != 1 {
		t.Fatalf("at 02:30: windows %v, membership asked %d times; want %s and 1", ids, m.calls, win)
	}
	end, ok, err := st.LatestCoverageEnd(context.Background(), r.org, host, r.now.Add(-12*time.Hour), r.now)
	if err != nil || !ok || !end.Equal(time.Date(2026, 11, 27, 3, 0, 0, 0, time.UTC)) || m.calls != 2 {
		t.Fatalf("the last 12 hours: %s, %v, %v, membership asked %d times; want 03:00 and 2", end, ok, err, m.calls)
	}
}
