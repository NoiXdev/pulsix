//go:build linux

package service

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/coreos/go-systemd/v22/dbus"
)

// TestNewSystemdListerIsTheDBusAdapterOnLinux confirms the registry-facing
// constructor wires the real adapter on Linux. It stops at construction —
// exercising ListUnits against a live systemd is the v0.3a e2e gate's job
// (agent container on Linux, Task 11), not a unit test's.
func TestNewSystemdListerIsTheDBusAdapterOnLinux(t *testing.T) {
	lister := newUnitLister()
	if _, ok := lister.(dbusLister); !ok {
		t.Fatalf("newUnitLister() = %T, want dbusLister", lister)
	}
}

var _ unitLister = dbusLister{}

// fakeBus answers ListUnitsByNames with a fixed reply and records what it
// was asked.
type fakeBus struct {
	reply []dbus.UnitStatus
	err   error
	asked [][]string
}

func (f *fakeBus) ListUnitsByNamesContext(_ context.Context, units []string) ([]dbus.UnitStatus, error) {
	f.asked = append(f.asked, units)
	return f.reply, f.err
}

func TestQueryOneUnit(t *testing.T) {
	cases := []struct {
		name      string
		reply     []dbus.UnitStatus
		err       error
		want      systemdUnit
		wantFound bool
		wantErr   bool
	}{
		{name: "skipped", reply: nil},
		{
			// An alias comes back under the unit's real id; the
			// answer still belongs to the one name asked.
			name:      "alias",
			reply:     []dbus.UnitStatus{{Name: "ssh.service", LoadState: "loaded", ActiveState: "active"}},
			want:      systemdUnit{LoadState: "loaded", ActiveState: "active"},
			wantFound: true,
		},
		{
			name:      "not found",
			reply:     []dbus.UnitStatus{{Name: "ghost.service", LoadState: "not-found", ActiveState: "inactive"}},
			want:      systemdUnit{LoadState: "not-found", ActiveState: "inactive"},
			wantFound: true,
		},
		{name: "two answers", reply: []dbus.UnitStatus{{Name: "a.service"}, {Name: "b.service"}}, wantErr: true},
		{name: "bus error", err: errors.New("bus gone"), wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bus := &fakeBus{reply: tc.reply, err: tc.err}
			got, found, err := queryOneUnit(context.Background(), bus, "sshd.service")
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if got != tc.want || found != tc.wantFound {
				t.Errorf("got %+v found %v, want %+v found %v", got, found, tc.want, tc.wantFound)
			}
			if len(bus.asked) != 1 || len(bus.asked[0]) != 1 || bus.asked[0][0] != "sshd.service" {
				t.Errorf("asked = %v, want one call for sshd.service", bus.asked)
			}
		})
	}
}

// TestDBusListerNamesAnUnreachableSystemd: with no system bus to reach
// (the address points at nothing), the check fails naming systemd rather
// than reporting every unit unknown.
func TestDBusListerNamesAnUnreachableSystemd(t *testing.T) {
	t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", "unix:path="+filepath.Join(t.TempDir(), "no-bus"))
	got, err := dbusLister{}.States(context.Background(), []string{"ssh.service"})
	if err == nil || got != nil || !strings.HasPrefix(err.Error(), "connect to systemd: ") {
		t.Fatalf("States without a bus = %v, %v", got, err)
	}
}

// TestDBusListerAsksSystemdOneNameAtATime runs the real adapter against a
// fake system bus: each distinct unit name is asked on its own, an alias
// answered under the unit's real id still lands on the name asked, a name
// systemd skips reads unknown, and the connection is closed afterwards.
func TestDBusListerAsksSystemdOneNameAtATime(t *testing.T) {
	bus := startFakeSystemBus(t, map[string]dbus.UnitStatus{
		"sshd.service": {Name: "ssh.service", LoadState: "loaded", ActiveState: "active", Path: "/org/freedesktop/systemd1/unit/ssh_2eservice"},
		"cron.service": {Name: "cron.service", LoadState: "loaded", ActiveState: "failed", Path: "/org/freedesktop/systemd1/unit/cron_2eservice"},
	})
	got, err := dbusLister{}.States(context.Background(), []string{"sshd", "cron.service", "sshd.service", "nope"})
	if err != nil {
		t.Fatalf("States = %v", err)
	}
	want := map[string]string{"sshd": "active", "cron.service": "failed", "sshd.service": "active", "nope": "unknown"}
	for name, label := range want {
		if got[name].Label != label || got[name].Err != nil {
			t.Errorf("%s = %+v, want %s", name, got[name], label)
		}
	}
	if len(got) != len(want) {
		t.Errorf("States = %v, want %d entries", got, len(want))
	}
	asked := bus.askedNames()
	wantAsked := []string{"sshd.service", "cron.service", "nope.service"}
	if len(asked) != len(wantAsked) {
		t.Fatalf("asked = %v, want %v one at a time", asked, wantAsked)
	}
	for i, names := range asked {
		if len(names) != 1 || names[0] != wantAsked[i] {
			t.Errorf("call %d asked %v, want [%s]", i, names, wantAsked[i])
		}
	}
	// go-systemd opens two connections (calls and signals) per Collect.
	if n := bus.connections(); n != 2 {
		t.Errorf("connections = %d, want 2", n)
	}
}
