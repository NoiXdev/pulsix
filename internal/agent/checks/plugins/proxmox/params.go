package proxmox

import (
	"strconv"

	"github.com/noixdev/pulsix/internal/agent/checks"
)

// selection is a guests or expected_running list: VMIDs and names.
type selection struct {
	ids   map[string]bool
	names map[string]bool
}

func readSelection(params map[string]any, key string) (selection, bool, error) {
	values, present, err := checks.ParamStrings(params, key)
	if err != nil || !present || len(values) == 0 {
		return selection{}, false, err
	}
	s := selection{ids: map[string]bool{}, names: map[string]bool{}}
	for _, v := range values {
		if _, err := strconv.ParseUint(v, 10, 32); err == nil {
			s.ids[v] = true
		} else {
			s.names[v] = true
		}
	}
	return s, true, nil
}

func (s selection) has(vmid, name string) bool {
	return s.ids[vmid] || (name != "" && s.names[name])
}
