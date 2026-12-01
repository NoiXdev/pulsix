//go:build linux

package service

import (
	"context"
	"fmt"

	"github.com/coreos/go-systemd/v22/dbus"
)

// dbusLister is the real unitLister: one systemd system-bus connection per
// Collect call, closed immediately after — check intervals are tens of
// seconds apart, so a fresh connection each time costs nothing and avoids
// keeping a stale bus session open between runs.
type dbusLister struct{}

func newUnitLister() unitLister { return dbusLister{} }

func (dbusLister) States(ctx context.Context, units []string) (map[string]unitResult, error) {
	conn, err := dbus.NewSystemConnectionContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("connect to systemd: %w", err)
	}
	defer conn.Close()

	return systemdStates(ctx, func(ctx context.Context, name string) (systemdUnit, bool, error) {
		return queryOneUnit(ctx, conn, name)
	}, units)
}

// unitsByNames is the one systemd call the lister makes, narrowed so tests
// can answer it without a bus.
type unitsByNames interface {
	ListUnitsByNamesContext(ctx context.Context, units []string) ([]dbus.UnitStatus, error)
}

// queryOneUnit asks systemd's ListUnitsByNames about a single name. systemd
// answers each valid name exactly once, under the unit's real id (an alias
// such as sshd.service comes back as ssh.service), and skips an invalid
// one; asking for one name at a time is what lets the answer be mapped
// back to it.
func queryOneUnit(ctx context.Context, bus unitsByNames, name string) (systemdUnit, bool, error) {
	statuses, err := bus.ListUnitsByNamesContext(ctx, []string{name})
	if err != nil {
		return systemdUnit{}, false, fmt.Errorf("list units: %w", err)
	}
	switch len(statuses) {
	case 0:
		return systemdUnit{}, false, nil
	case 1:
		return systemdUnit{LoadState: statuses[0].LoadState, ActiveState: statuses[0].ActiveState}, true, nil
	default:
		return systemdUnit{}, false, fmt.Errorf("list units: %d answers for one name", len(statuses))
	}
}
