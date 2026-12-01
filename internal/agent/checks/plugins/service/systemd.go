package service

import (
	"context"
	"fmt"
	"strings"
)

// systemdUnitTypes are the unit type suffixes systemd accepts
// (src/basic/unit-def.c, unit_type_table). A name ending in one of them is
// already a unit name; systemd skips any other name without an answer.
var systemdUnitTypes = map[string]bool{
	"service": true, "socket": true, "target": true, "device": true,
	"mount": true, "automount": true, "swap": true, "timer": true,
	"path": true, "slice": true, "scope": true,
}

// systemdUnitName is the name the agent asks systemd for: name itself when
// it ends in a unit type suffix, else name + ".service", the way systemctl
// reads "sshd" as "sshd.service". Any other dot is part of the name
// ("php8.2-fpm" is "php8.2-fpm.service").
func systemdUnitName(name string) string {
	if i := strings.LastIndexByte(name, '.'); i > 0 && systemdUnitTypes[name[i+1:]] {
		return name
	}
	return name + ".service"
}

// systemdUnit is systemd's answer for one unit.
type systemdUnit struct {
	LoadState   string
	ActiveState string
}

// unitQuery asks systemd about exactly one unit name. found is false when
// systemd answered nothing for it, which it does for a name it does not
// accept as a unit name.
type unitQuery func(ctx context.Context, name string) (u systemdUnit, found bool, err error)

// systemdStates looks every requested unit up with one query per distinct
// systemd name and keys each result by the name as requested. systemd
// answers an alias under the unit's real id (sshd.service comes back as
// ssh.service on Debian), so the answer's own name is never used: one name
// per query makes the mapping positional and unambiguous. A unit systemd
// skips or does not know reads "unknown". A query error fails the batch.
func systemdStates(ctx context.Context, query unitQuery, units []string) (map[string]unitResult, error) {
	asked := make(map[string]unitResult, len(units))
	out := make(map[string]unitResult, len(units))
	for _, u := range units {
		name := systemdUnitName(u)
		r, ok := asked[name]
		if !ok {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			unit, found, err := query(ctx, name)
			if err != nil {
				return nil, fmt.Errorf("unit %s: %w", name, err)
			}
			r = unitResult{Label: "unknown"}
			if found {
				r.Label = systemdLabel(unit.LoadState, unit.ActiveState)
			}
			asked[name] = r
		}
		out[u] = r
	}
	return out, nil
}
