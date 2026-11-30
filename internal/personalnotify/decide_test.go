package personalnotify

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/notifyprefs"
	"github.com/noixdev/pulsix/internal/rules"
	"github.com/noixdev/pulsix/internal/tenancy"
)

func TestDecide(t *testing.T) {
	now := time.Now()
	open := alerts.Alert{Severity: rules.StateCrit}
	acked := alerts.Alert{Severity: rules.StateCrit, AckAt: &now, AckSeverity: rules.StateCrit}
	ackedHigher := alerts.Alert{Severity: rules.StateWarn, AckAt: &now, AckSeverity: rules.StateCrit}
	// A rise past the acknowledgement voids it: acknowledged_severity is
	// cleared, acknowledged_at stays (alerts design decision 2).
	overtaken := alerts.Alert{Severity: rules.StateCrit, AckAt: &now}
	closed := alerts.Alert{Severity: rules.StateCrit, ClosedAt: &now}
	tests := []struct {
		name  string
		kind  alerts.EventKind
		a     alerts.Alert
		muted bool
		want  verdict
	}{
		{"an opening announces", alerts.EventOpened, open, false, verdictAnnounce},
		{"a severity rise announces", alerts.EventSeverityRaised, open, false, verdictAnnounce},
		{"the end of a snooze announces", alerts.EventUnsnoozed, open, false, verdictAnnounce},
		{"a muted alert waits", alerts.EventOpened, open, true, verdictHold},
		{"an acknowledged alert says nothing further", alerts.EventSeverityRaised, acked, false, verdictDone},
		{"an acknowledgement at crit still covers a warning", alerts.EventSeverityRaised, ackedHigher, false, verdictDone},
		{"a rise past the acknowledgement announces", alerts.EventSeverityRaised, overtaken, false, verdictAnnounce},
		{"a rise past the acknowledgement waits out a mute", alerts.EventSeverityRaised, overtaken, true, verdictHold},
		{"an alert closed by now is not announced", alerts.EventOpened, closed, false, verdictDone},
		{"a close resolves", alerts.EventClosed, closed, false, verdictResolve},
		{"a close resolves through a mute", alerts.EventClosed, closed, true, verdictResolve},
		{"a close of an acknowledged alert resolves", alerts.EventClosed, alerts.Alert{AckAt: &now, ClosedAt: &now}, false, verdictResolve},
		{"an acknowledgement says nothing", alerts.EventAcknowledged, open, false, verdictDone},
		{"a snooze says nothing", alerts.EventSnoozed, open, false, verdictDone},
		{"an escalation says nothing", alerts.EventEscalated, open, false, verdictDone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := decide(tt.kind, tt.a, tt.muted); got != tt.want {
				t.Fatalf("decide = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestRowOf(t *testing.T) {
	for s, want := range map[rules.State]notifyprefs.Event{
		rules.StateCrit: notifyprefs.EventAlertCritical, rules.StateWarn: notifyprefs.EventAlertWarning, rules.StateUnknown: notifyprefs.EventAlertUnknown,
	} {
		if got := rowOf(s); got != want {
			t.Errorf("rowOf(%s) = %s", s, got)
		}
	}
}

func TestAlertNoticeNamesNoDetail(t *testing.T) {
	host, cluster, node := uuid.New(), uuid.New(), uuid.New()
	a := alerts.AlertWithHost{Alert: alerts.Alert{ID: uuid.New(), Severity: rules.StateWarn, Detail: "disk 97% full: secret",
		Subject: alerts.Subject{HostID: host, CheckKey: "disk", Item: "/var"}}, HostName: "web-1"}
	n := alertNotice(a, notifyprefs.EventAlertWarning)
	if n.Subject != (Subject{Host: "web-1", Check: "disk", Item: "/var", Severity: "warn"}) || n.Link != "alerts?host="+host.String() || n.HostID != host {
		t.Fatalf("host notice = %+v", n)
	}
	c := alerts.AlertWithHost{Alert: alerts.Alert{ID: uuid.New(), Severity: rules.StateCrit,
		Subject: alerts.Subject{ClusterID: cluster, CheckKey: "proxmox"}}, ClusterName: "pve", StandaloneHostID: node}
	n = alertNotice(c, notifyprefs.EventAlertCritical)
	if n.Subject.Host != "pve" || n.Link != "clusters/"+cluster.String() || n.HostID != node {
		t.Fatalf("cluster notice = %+v", n)
	}
}

// TestFanOutSkipsMembersWithoutThePermission: the role decides first,
// then the told set, then the resolved in-app cell (plan R11).
func TestFanOutSkipsMembersWithoutThePermission(t *testing.T) {
	org := uuid.New()
	viewer, op, ext, off := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	members := []member{
		{user: viewer, role: tenancy.RoleViewer},
		{user: op, role: tenancy.RoleOperator},
		{user: ext, role: tenancy.RoleViewer, extras: []tenancy.Permission{tenancy.PermDevicesApprove}},
		{user: off, role: tenancy.RoleOwner},
	}
	prefs := notifyprefs.NewPrefs([]notifyprefs.Rule{
		{Layer: notifyprefs.LayerUser, UserID: off, Cell: notifyprefs.Cell{Event: notifyprefs.EventDeviceWaiting, Kind: notifyprefs.KindInApp}},
		{Layer: notifyprefs.LayerUserOrg, UserID: viewer, OrgID: org, Cell: notifyprefs.Cell{Event: notifyprefs.EventAlertResolved, Kind: notifyprefs.KindInApp}, Enabled: true},
		{Layer: notifyprefs.LayerUserOrg, UserID: op, OrgID: org, Cell: notifyprefs.Cell{Event: notifyprefs.EventAlertResolved, Kind: notifyprefs.KindInApp}, Enabled: true},
	})
	sorted := func(ids []uuid.UUID) []uuid.UUID {
		slices.SortFunc(ids, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
		return ids
	}
	got := fanOut(Notice{Event: notifyprefs.EventDeviceWaiting}, notifyprefs.KindInApp, members, prefs, org, nil, nil)
	if want := sorted([]uuid.UUID{op, ext}); !slices.Equal(sorted(got), want) {
		t.Fatalf("devices to %v, want %v", got, want)
	}
	got = fanOut(Notice{Event: notifyprefs.EventRunRequestWaiting}, notifyprefs.KindInApp, members, prefs, org, nil, nil)
	if want := sorted([]uuid.UUID{op, off}); !slices.Equal(sorted(got), want) {
		t.Fatalf("run requests to %v, want %v", got, want)
	}
	got = fanOut(Notice{Event: notifyprefs.EventRunRequestWaiting, ExcludeUser: op}, notifyprefs.KindInApp, members, prefs, org, nil, nil)
	if !slices.Equal(got, []uuid.UUID{off}) {
		t.Fatalf("own request to %v, want only the other approver", got)
	}
	got = fanOut(Notice{Event: notifyprefs.EventAlertResolved}, notifyprefs.KindInApp, members, prefs, org, nil, map[uuid.UUID]bool{viewer: true})
	if !slices.Equal(got, []uuid.UUID{viewer}) {
		t.Fatalf("resolved to %v, want only the told viewer", got)
	}
	// E-mail is off unless chosen (4.44b R10), and asked by its own cell.
	if got = fanOut(Notice{Event: notifyprefs.EventDeviceWaiting}, notifyprefs.KindEmail, members, prefs, org, nil, nil); len(got) != 0 {
		t.Fatalf("device mail by default to %v", got)
	}
	mailPrefs := notifyprefs.NewPrefs([]notifyprefs.Rule{
		{Layer: notifyprefs.LayerUser, UserID: viewer, Cell: notifyprefs.Cell{Event: notifyprefs.EventDeviceWaiting, Kind: notifyprefs.KindEmail}, Enabled: true},
		{Layer: notifyprefs.LayerUser, UserID: ext, Cell: notifyprefs.Cell{Event: notifyprefs.EventDeviceWaiting, Kind: notifyprefs.KindEmail}, Enabled: true},
	})
	if got = fanOut(Notice{Event: notifyprefs.EventDeviceWaiting}, notifyprefs.KindEmail, members, mailPrefs, org, nil, nil); !slices.Equal(got, []uuid.UUID{ext}) {
		t.Fatalf("device mail to %v, want only the member allowed to approve devices", got)
	}
}

func TestBeforeSnoozeEnded(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	ended, running := now.Add(-time.Minute), now.Add(time.Minute)
	for name, tc := range map[string]struct {
		at    time.Time
		until *time.Time
		want  bool
	}{
		"never snoozed":                      {now.Add(-time.Hour), nil, false},
		"announced before, snooze ran out":   {now.Add(-time.Hour), &ended, true},
		"announced after the snooze ran out": {now, &ended, false},
		"snooze still running":               {now.Add(-time.Hour), &running, false},
	} {
		if got := beforeSnoozeEnded(tc.at, alerts.Alert{SnoozedUntil: tc.until}, now); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}
