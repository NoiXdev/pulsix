package checkplugins_test

import (
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/checkplugins"
)

// TestProxmoxParams (backlog 3.133): guests and expected_running are lists
// of VMIDs or names, at most 256 of 128 bytes, no control characters.
func TestProxmoxParams(t *testing.T) {
	runParamCases(t, []paramCase{
		{"proxmox empty", "proxmox", map[string]any{}, true},
		{"proxmox guests", "proxmox", map[string]any{"guests": []any{"101", "web01"}}, true},
		{"proxmox expected", "proxmox", map[string]any{"expected_running": []any{"203"}}, true},
		{"proxmox 257 guests", "proxmox", map[string]any{"guests": anyList(257, "g")}, false},
		{"proxmox long name", "proxmox", map[string]any{"guests": []any{strings.Repeat("a", 129)}}, false},
		{"proxmox control char", "proxmox", map[string]any{"expected_running": []any{"a\nb"}}, false},
		{"proxmox unknown key", "proxmox", map[string]any{"token": "x"}, false},
	})
}

func TestProxmoxItemAsked(t *testing.T) {
	tests := []struct {
		name   string
		params map[string]any
		item   string
		want   bool
	}{
		{"no list asks for every guest", nil, "qemu/101", true},
		{"a listed VMID", map[string]any{"guests": []any{"101"}}, "qemu/101", true},
		{"the same VMID as a container", map[string]any{"guests": []any{"101"}}, "lxc/101", true},
		{"an unlisted VMID", map[string]any{"guests": []any{"101"}}, "qemu/102", false},
		{"a name may be any guest", map[string]any{"guests": []any{"101", "db"}}, "lxc/203", true},
		{"the node is always asked", map[string]any{"guests": []any{"101"}}, "node", true},
		{"storages are always asked", map[string]any{"guests": []any{"101"}}, "storage/local", true},
		{"members are always asked", map[string]any{"guests": []any{"101"}}, "member/pve2", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkplugins.AsksForItem("proxmox", tc.params, tc.item); got != tc.want {
				t.Fatalf("AsksForItem(proxmox, %v, %q) = %v, want %v", tc.params, tc.item, got, tc.want)
			}
		})
	}
}
