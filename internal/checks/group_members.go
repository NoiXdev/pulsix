package checks

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/hosts/selector"
)

// MemberMode is a host's manual entry in a monitoring group (backlog 4.1).
type MemberMode string

const (
	// MemberAdded makes the host a member whether or not the selector
	// matches it.
	MemberAdded MemberMode = "added"
	// MemberExcluded keeps the host out even though the selector matches
	// it.
	MemberExcluded MemberMode = "excluded"
)

// GroupMember is one manual entry: a host added to or excluded from a
// group. A host has at most one entry per group. UpdatedAt is when it got
// its current mode.
type GroupMember struct {
	OrgID, GroupID, HostID uuid.UUID
	Mode                   MemberMode
	UpdatedAt              time.Time
}

// MemberSource says why a host is listed with a group.
type MemberSource string

const (
	// SourceSelector: the selector matches the host and it has no entry.
	SourceSelector MemberSource = "selector"
	// SourceAdded: the host is a member by its entry.
	SourceAdded MemberSource = "added"
	// SourceExcluded: the host is not a member by its entry, whether or
	// not the selector matches it.
	SourceExcluded MemberSource = "excluded"
)

// SourceChild: the host is a member through a child group, not by
// the group's own selector or entries (backlog 4.1a); Via names the
// child.
const SourceChild MemberSource = "child"

// SourceFiltered: the host is added by hand, but the group's parent keeps
// it out — a within_parent group's parent does not have it, or an
// ancestor excludes it (backlog 4.1a) — so it is not a member.
const SourceFiltered MemberSource = "filtered"

// GroupHost is a host listed with a group and why. Via is the child group
// a SourceChild host comes through, uuid.Nil otherwise.
type GroupHost struct {
	HostID uuid.UUID
	Source MemberSource
	Via    uuid.UUID
}

// listedHosts is the one membership rule (backlog 4.1): the hosts the
// selector matched, plus the added hosts, minus the excluded hosts — every
// host either produces, each once, marked by why. Selector matches come
// first in their given order, then the entries not matched, in theirs.
// Exclusion is applied last, so it beats the selector and an add alike.
func listedHosts(selected []uuid.UUID, entries []GroupMember) []GroupHost {
	mode := make(map[uuid.UUID]MemberMode, len(entries))
	for _, e := range entries {
		if mode[e.HostID] != MemberExcluded {
			mode[e.HostID] = e.Mode
		}
	}
	out := make([]GroupHost, 0, len(selected)+len(entries))
	seen := make(map[uuid.UUID]bool, len(selected)+len(entries))
	add := func(id uuid.UUID, src MemberSource) {
		if seen[id] {
			return
		}
		seen[id] = true
		switch mode[id] {
		case MemberExcluded:
			src = SourceExcluded
		case MemberAdded:
			src = SourceAdded
		}
		out = append(out, GroupHost{HostID: id, Source: src})
	}
	for _, id := range selected {
		add(id, SourceSelector)
	}
	for _, e := range entries {
		add(e.HostID, SourceAdded)
	}
	return out
}

// memberSet is listedHosts' members: every listed host not excluded.
func memberSet(selected []uuid.UUID, entries []GroupMember) map[uuid.UUID]struct{} {
	listed := listedHosts(selected, entries)
	set := make(map[uuid.UUID]struct{}, len(listed))
	for _, h := range listed {
		if h.Source != SourceExcluded {
			set[h.HostID] = struct{}{}
		}
	}
	return set
}

// selectorMatches expands a group's stored selector through the matcher.
// An empty selector matches no host and needs no matcher (R2: a group of
// added hosts only).
func (s *Service) selectorMatches(ctx context.Context, orgID uuid.UUID, sel string) ([]uuid.UUID, error) {
	if strings.TrimSpace(sel) == "" {
		return nil, nil
	}
	if s.matcher == nil {
		return nil, errors.New("checks: expand group: service was built without WithMatcher")
	}
	return s.matcher.MatchingHosts(ctx, orgID, sel)
}

// entriesByGroup reads orgID's manual entries keyed by group.
func (s *Service) entriesByGroup(ctx context.Context, orgID uuid.UUID) (map[uuid.UUID][]GroupMember, error) {
	entries, err := s.store.ListGroupMembers(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("list monitoring group members: %w", err)
	}
	out := map[uuid.UUID][]GroupMember{}
	for _, e := range entries {
		out[e.GroupID] = append(out[e.GroupID], e)
	}
	return out, nil
}

// expandGroups is the membership of groups along their tree (backlog 4.1a,
// membershipOf), the one place a group's selector and entries are
// combined: loadResolveBundle (the resolver, the 3.19 cache, GroupsForHost,
// ResolveForEvaluation) and GroupMembers (probe vantages, the fleet
// filter, status pages) both read it. groups must hold every ancestor of
// each of its groups. No group reads nothing.
func (s *Service) expandGroups(ctx context.Context, orgID uuid.UUID, groups []Group) (treeMembership, error) {
	if len(groups) == 0 {
		return membershipOf(nil, nil, nil), nil
	}
	entries, err := s.entriesByGroup(ctx, orgID)
	if err != nil {
		return treeMembership{}, err
	}
	selected := make(map[uuid.UUID][]uuid.UUID, len(groups))
	for _, g := range groups {
		ids, err := s.selectorMatches(ctx, orgID, g.Selector)
		if err != nil {
			return treeMembership{}, fmt.Errorf("expand group %s: %w", g.ID, err)
		}
		selected[g.ID] = ids
	}
	return membershipOf(groups, selected, entries), nil
}

// expandOne is the membership of the group id in groups (the
// organization's), expanding only the groups it depends on: its ancestors
// and its subtree. ErrNotFound when groups has no such group.
func (s *Service) expandOne(ctx context.Context, orgID uuid.UUID, groups []Group, id uuid.UUID) (treeMembership, error) {
	if !slices.ContainsFunc(groups, func(g Group) bool { return g.ID == id }) {
		return treeMembership{}, ErrNotFound
	}
	return s.expandGroups(ctx, orgID, closureOf(groups, id))
}

// GroupMembers returns the hosts of the group identified by (orgID,
// groupID) now: its direct members — its selector's matches plus its added
// hosts, filtered by its parent when within_parent, minus the hosts it or
// an ancestor excludes — and every descendant group's members (backlog
// 4.1a). This is the membership the resolver, alert routing and muting
// use. ErrNotFound when the organization has no such group. Sorted by id.
//
// With WithResolveCache it reads the cached bundle (fix round 1, M-2): the
// organization's generation is read and the selectors are expanded only
// when it moved, however often the probe runner or alerts ask.
func (s *Service) GroupMembers(ctx context.Context, orgID, groupID uuid.UUID) ([]uuid.UUID, error) {
	m, err := s.membershipOf(ctx, orgID, groupID)
	if err != nil {
		return nil, err
	}
	return sortedSet(m.members[groupID]), nil
}

// membershipOf is the membership GroupMembers and GroupHosts read for
// groupID: the cached bundle's with WithResolveCache, otherwise a fresh
// expansion of the group's ancestors and subtree only. ErrNotFound when
// the organization has no such group.
func (s *Service) membershipOf(ctx context.Context, orgID, groupID uuid.UUID) (treeMembership, error) {
	if s.resolveCache != nil {
		b, err := s.bundle(ctx, orgID)
		if err != nil {
			return treeMembership{}, err
		}
		if !slices.ContainsFunc(b.groups, func(g Group) bool { return g.ID == groupID }) {
			return treeMembership{}, ErrNotFound
		}
		return b.membership, nil
	}
	groups, err := s.store.List(ctx, orgID)
	if err != nil {
		return treeMembership{}, err
	}
	return s.expandOne(ctx, orgID, groups, groupID)
}

func sortedSet(set hostSet) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	slices.SortFunc(out, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	return out
}

// GroupHosts lists every host of the group, each marked by why (the
// members list): its direct members by selector or entry, its descendants'
// members as SourceChild with the child they come through, its excluded
// hosts (listed although not members) and its added hosts its parent keeps
// out (SourceFiltered).
func (s *Service) GroupHosts(ctx context.Context, orgID, groupID uuid.UUID) ([]GroupHost, error) {
	m, err := s.membershipOf(ctx, orgID, groupID)
	if err != nil {
		return nil, err
	}
	return listing(m, groupID), nil
}

// PreviewGroup is GroupHosts for a selector being typed into a saved
// group's editor: the typed text, held to selector.Parse (empty allowed),
// in the group's saved place in the tree, with its saved entries applied.
func (s *Service) PreviewGroup(ctx context.Context, orgID, groupID uuid.UUID, sel string) ([]GroupHost, error) {
	return s.PreviewPlaced(ctx, orgID, PlacedPreview{GroupID: &groupID, Selector: sel, KeepParent: true, KeepMode: true})
}

// PlacedPreview is a group as its editor holds it before saving (backlog
// 4.1a, plan R15): a saved group (GroupID) or a new one, the typed
// selector, and the parent and mode it would be saved with. For a saved
// group KeepParent and KeepMode use the saved ones, as an update that
// leaves them out does (fix round 1, M-3); a new group ignores both.
type PlacedPreview struct {
	GroupID    *uuid.UUID
	Selector   string
	ParentID   *uuid.UUID
	Mode       MembershipMode
	KeepParent bool
	KeepMode   bool
}

// PreviewPlaced lists the hosts the group would have if saved as in: the
// selector held to selector.Parse, the place held to the same rules a save
// applies (a cycle or a depth over five is ErrInvalidInput), a saved
// group's entries and children applied. ErrNotFound for an unknown group.
func (s *Service) PreviewPlaced(ctx context.Context, orgID uuid.UUID, in PlacedPreview) ([]GroupHost, error) {
	sel := strings.TrimSpace(in.Selector)
	if err := validateSelector(sel); err != nil {
		return nil, err
	}
	groups, err := s.store.List(ctx, orgID)
	if err != nil {
		return nil, err
	}
	self := uuid.Nil
	g := Group{OrgID: orgID}
	if in.GroupID != nil {
		i := slices.IndexFunc(groups, func(x Group) bool { return x.ID == *in.GroupID })
		if i < 0 {
			return nil, ErrNotFound
		}
		self, g = *in.GroupID, groups[i]
		groups = slices.Delete(slices.Clone(groups), i, i+1)
		if in.KeepParent {
			in.ParentID = g.ParentID
		}
		if in.KeepMode {
			in.Mode = g.Mode
			if in.ParentID == nil {
				in.Mode = ModeNone
			}
		}
	}
	mode, err := normalizePlace(append(slices.Clone(groups), g), self, in.ParentID, in.Mode)
	if err != nil {
		return nil, err
	}
	if self == uuid.Nil {
		g.ID = s.newID()
	}
	g.Selector, g.ParentID, g.Mode = sel, in.ParentID, mode
	m, err := s.expandOne(ctx, orgID, append(groups, g), g.ID)
	if err != nil {
		return nil, err
	}
	return listing(m, g.ID), nil
}

// listing is GroupHosts' answer for id from its membership: the hosts
// its selector matched or that have an entry, marked by why, then the
// members it has only through a child.
func listing(m treeMembership, id uuid.UUID) []GroupHost {
	out := []GroupHost{}
	seen := hostSet{}
	for _, h := range listedHosts(m.selected[id], m.entries[id]) {
		seen[h.HostID] = struct{}{}
		_, direct := m.direct[id][h.HostID]
		_, member := m.members[id][h.HostID]
		switch {
		case h.Source == SourceExcluded, direct:
			out = append(out, h)
		case member:
			out = append(out, GroupHost{HostID: h.HostID, Source: SourceChild, Via: m.via[id][h.HostID]})
		case h.Source == SourceAdded:
			out = append(out, GroupHost{HostID: h.HostID, Source: SourceFiltered})
		}
	}
	for _, h := range sortedSet(m.members[id]) {
		if _, done := seen[h]; !done {
			out = append(out, GroupHost{HostID: h, Source: SourceChild, Via: m.via[id][h]})
		}
	}
	return out
}

// validateSelector holds a selector a person writes to selector.Parse; an
// empty one is a group of added hosts only (R2).
func validateSelector(sel string) error {
	if sel == "" {
		return nil
	}
	if _, err := selector.Parse(sel); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	return nil
}

// SetGroupMember adds hostID to or excludes it from the group identified by
// (orgID, groupID), replacing its other mode. changed is false when the
// host already had that mode: nothing was written. A group or host that is
// not the organization's is ErrNotFound; a mode other than added or
// excluded ErrInvalidInput.
func (s *Service) SetGroupMember(ctx context.Context, orgID, groupID, hostID uuid.UUID, mode MemberMode) (m GroupMember, changed bool, err error) {
	if mode != MemberAdded && mode != MemberExcluded {
		return GroupMember{}, false, fmt.Errorf("%w: mode must be added or excluded", ErrInvalidInput)
	}
	return s.store.SetGroupMember(ctx, GroupMember{OrgID: orgID, GroupID: groupID, HostID: hostID, Mode: mode})
}

// RemoveGroupMember removes hostID's entry from the group, handing it back
// to the selector; ErrNotFound when it has none.
func (s *Service) RemoveGroupMember(ctx context.Context, orgID, groupID, hostID uuid.UUID) error {
	return s.store.DeleteGroupMember(ctx, orgID, groupID, hostID)
}

// MemberGroups maps every member host of the group (its descendants'
// included) to the groups that host is in — the rule dialog's conflict
// answer asks it once instead of GroupsForHost per host (fix round 1,
// M-1). It reads the same bundle as GroupsForHost, the cached one with
// WithResolveCache. ErrNotFound when the organization has no such group.
func (s *Service) MemberGroups(ctx context.Context, orgID, groupID uuid.UUID) (map[uuid.UUID][]Group, error) {
	b, err := s.bundle(ctx, orgID)
	if err != nil {
		return nil, err
	}
	members, ok := b.groupHosts[groupID]
	if !slices.ContainsFunc(b.groups, func(g Group) bool { return g.ID == groupID }) || !ok {
		return nil, ErrNotFound
	}
	out := make(map[uuid.UUID][]Group, len(members))
	for h := range members {
		for _, g := range b.groups {
			if _, in := b.groupHosts[g.ID][h]; in {
				out[h] = append(out[h], g)
			}
		}
	}
	return out, nil
}
