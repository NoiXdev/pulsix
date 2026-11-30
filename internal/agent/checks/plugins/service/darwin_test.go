//go:build darwin

package service

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestLaunchctlListerUnknownLabel(t *testing.T) {
	res, err := newUnitLister().States(context.Background(), []string{"dev.noix.does-not-exist"})
	if err != nil {
		t.Fatalf("States: %v", err)
	}
	r := res["dev.noix.does-not-exist"]
	if r.Err != nil || r.Label != "unknown" {
		t.Errorf("result = %+v, want unknown", r)
	}
}

// TestLaunchctlListerRefusesAnUnsafeLaunchctl: as root (a guard set)
// launchctl must pass the guard; one that does not is not run.
func TestLaunchctlListerRefusesAnUnsafeLaunchctl(t *testing.T) {
	var asked string
	l := launchctlLister{safe: func(p string) error { asked = p; return errors.New("/bin is writable by group or others") }}
	_, err := l.States(context.Background(), []string{"dev.noix.x"})
	if err == nil || !strings.HasPrefix(err.Error(), "launchctl at /bin/launchctl is not safe to run as root (/bin is writable") || asked != "/bin/launchctl" {
		t.Fatalf("States = %v (asked %q)", err, asked)
	}
}

// TestNewUnitListerGuardsAsRoot: launchctl is vetted exactly when the
// agent runs as root.
func TestNewUnitListerGuardsAsRoot(t *testing.T) {
	l, ok := newUnitLister().(launchctlLister)
	if !ok || (l.safe != nil) != (os.Geteuid() == 0) {
		t.Fatalf("newUnitLister: %T, guard %v as euid %d", newUnitLister(), ok && l.safe != nil, os.Geteuid())
	}
}
