package virt

// The link pass and its memory (spec "Linking", fix round 1 B1/M11):
// when to relink, and the organization-wide pass itself; the rule is
// link.go's decideLinks.

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/google/uuid"
)

// changed records print under key and reports whether it differs from the
// last one, or the organization has a host held for a missing guest.
func (s *Service) changed(orgID uuid.UUID, key, print string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.prints[key] != print || s.pending[orgID]
}

func (s *Service) remember(orgID uuid.UUID, key, print string, pending bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if key != "" {
		s.prints[key] = print
	}
	s.pending[orgID] = pending
}

// rememberPrint records print under key and leaves the organization's
// pending hold as it is (re-review N4: a host without guests to relink
// must not clear another host's hold).
func (s *Service) rememberPrint(key, print string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prints[key] = print
}

func (s *Service) forget(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.prints, key)
}

// guestPrint is what of a node's guests the link rule reads.
func guestPrint(inv Inventory) string {
	rows := make([]string, len(inv.Guests))
	for i, g := range inv.Guests {
		macs := append([]string(nil), g.MACs...)
		sort.Strings(macs)
		rows[i] = strings.Join([]string{g.Type, g.ID, g.Status, strings.ToLower(g.SMBIOSUUID), strings.ToLower(strings.Join(macs, ","))}, "|")
	}
	sort.Strings(rows)
	return inv.Identity + "\n" + strings.Join(rows, "\n")
}

// HostFactsChanged relinks the organization's guests after a host
// reported its identifiers (machine_uuid, macs), when they differ from the
// last ones this process relinked for; nothing happens in an organization
// without guests.
func (s *Service) HostFactsChanged(ctx context.Context, orgID, hostID uuid.UUID, machineUUID, macs string) error {
	key, print := "f:"+hostID.String(), strings.ToLower(machineUUID)+"|"+strings.ToLower(macs)
	if !s.changed(orgID, key, print) {
		return nil
	}
	has, err := s.store.HasGuests(ctx, orgID)
	if err != nil {
		return err
	}
	if !has {
		s.rememberPrint(key, print)
		return nil
	}
	return s.Relink(ctx, orgID, key, print)
}

// Relink runs one link pass over the organization (the sweep, and a
// changed host); key and print, when key is set, are recorded as relinked.
func (s *Service) Relink(ctx context.Context, orgID uuid.UUID, key, print string) error {
	pending := false
	err := s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.store.Lock(ctx, orgID); err != nil {
			return err
		}
		var err error
		pending, err = s.relinkLocked(ctx, orgID)
		return err
	})
	if err != nil {
		return fmt.Errorf("relink: %w", err)
	}
	s.remember(orgID, key, print, pending)
	return nil
}

// relinkLocked runs the link rule and writes what changed. It reports
// whether a host is held for a missing guest, so the next inventories
// relink until the grace period has decided.
func (s *Service) relinkLocked(ctx context.Context, orgID uuid.UUID) (bool, error) {
	guests, hosts, links, err := s.store.LinkInputs(ctx, orgID)
	if err != nil {
		return false, err
	}
	results, kept := decideLinks(guests, hosts, links, s.now())
	var changed []LinkResult
	for i, r := range results {
		g := guests[i]
		if r.State != g.State || !sameID(r.Match, g.Match) {
			changed = append(changed, r)
		}
	}
	if len(changed) > 0 {
		if err := s.store.UpdateLinks(ctx, orgID, changed); err != nil {
			return false, err
		}
	}
	pending := false
	for _, l := range kept {
		pending = pending || l.MissingSince != nil
	}
	if !sameLinks(links, kept) {
		if err := s.store.SetHostLinks(ctx, orgID, kept); err != nil {
			return false, err
		}
	}
	return pending, nil
}

func sameLinks(a, b []HostLink) bool {
	if len(a) != len(b) {
		return false
	}
	byHost := make(map[uuid.UUID]HostLink, len(a))
	for _, l := range a {
		byHost[l.HostID] = l
	}
	for _, l := range b {
		o, ok := byHost[l.HostID]
		if !ok || o.ClusterID != l.ClusterID || o.GuestID != l.GuestID || (o.MissingSince == nil) != (l.MissingSince == nil) ||
			(o.MissingSince != nil && !o.MissingSince.Equal(*l.MissingSince)) {
			return false
		}
	}
	return true
}

func sameID(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
