package virt

// The migration rule's item forget (spec "Migration"): what an inventory
// no longer lists is forgotten on the reporting host at once.

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
)

// forgetPrefixes are the items the inventory is authoritative for: a
// guest, a storage, a member or a replication job it no longer lists is
// forgotten on the reporting host at once (spec "Migration"). "node" and
// "cluster" are never forgotten here.
var forgetPrefixes = []string{"qemu/", "lxc/", "storage/", "member/", "replication/"}

// keptItems are the items of the forget prefixes the inventory lists.
func keptItems(inv Inventory) map[string]bool {
	keep := map[string]bool{}
	for _, g := range inv.Guests {
		keep[g.Type+"/"+g.ID] = true
	}
	for _, st := range inv.Storages {
		keep["storage/"+st.Name] = true
	}
	for _, m := range inv.Members {
		keep["member/"+m.Name] = true
	}
	if inv.Proxmox != nil {
		for _, j := range inv.Proxmox.Replication {
			keep["replication/"+j.ID] = true
		}
	}
	return keep
}

// redactedMarker is the agent's placeholder for a secret value
// (internal/agent/secrets.Redacted; a test keeps the two equal).
const redactedMarker = "[secret]"

// itemsToForget are the host's items under a forget prefix the inventory
// does not list.
func itemsToForget(items []string, keep map[string]bool) []string {
	var out []string
	for _, it := range items {
		// An item the agent redacted (a secret value inside a VMID or a
		// storage name) cannot be compared with the inventory, which keeps
		// VMIDs verbatim; it is left to the item expiry (re-review R2-1).
		if keep[it] || strings.Contains(it, redactedMarker) {
			continue
		}
		for _, p := range forgetPrefixes {
			if strings.HasPrefix(it, p) {
				out = append(out, it)
				break
			}
		}
	}
	return out
}

func (s *Service) forgetGone(ctx context.Context, orgID, hostID uuid.UUID, inv Inventory) {
	if s.items == nil {
		return
	}
	items, err := s.items.ItemsOfCheck(ctx, orgID, hostID, inv.CheckKey)
	if err != nil {
		s.log.WarnContext(ctx, "list items for the inventory; the next inventory tries again",
			"org_id", orgID, "host_id", hostID, "check_key", inv.CheckKey, "err", err)
		return
	}
	for _, it := range itemsToForget(items, keptItems(inv)) {
		if err := s.items.ForgetItem(ctx, orgID, hostID, inv.CheckKey, it); err != nil && !errors.Is(err, checks.ErrNotFound) {
			s.log.WarnContext(ctx, "forget an item the inventory no longer lists; the next inventory tries again",
				"org_id", orgID, "host_id", hostID, "check_key", inv.CheckKey, "item", it, "err", err)
		}
	}
}
