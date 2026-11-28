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

// GroupHost is a host listed with a group and why.
type GroupHost struct {
	HostID uuid.UUID
	Source MemberSource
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

// expandGroups is every group's member set, the one place a group's
// selector and its entries are combined: loadResolveBundle (the resolver,
// the 3.19 cache, GroupsForHost, ResolveForEvaluation) and GroupMembers
// (probe vantages, the fleet filter) both read it. No group reads nothing.
func (s *Service) expandGroups(ctx context.Context, orgID uuid.UUID, groups []Group) (map[uuid.UUID]map[uuid.UUID]struct{}, error) {
	out := make(map[uuid.UUID]map[uuid.UUID]struct{}, len(groups))
	if len(groups) == 0 {
		return out, nil
	}
	entries, err := s.entriesByGroup(ctx, orgID)
	if err != nil {
		return nil, err
	}
	for _, g := range groups {
		ids, err := s.selectorMatches(ctx, orgID, g.Selector)
		if err != nil {
			return nil, fmt.Errorf("expand group %s: %w", g.ID, err)
		}
		out[g.ID] = memberSet(ids, entries[g.ID])
	}
	return out, nil
}

// GroupMembers returns the hosts of the group identified by (orgID,
// groupID) now: its selector's matches, plus its added hosts, minus its
// excluded hosts — the membership the resolver, alert routing and muting
// use. ErrNotFound when the organization has no such group. Order is not
// significant.
func (s *Service) GroupMembers(ctx context.Context, orgID, groupID uuid.UUID) ([]uuid.UUID, error) {
	g, err := s.GetGroup(ctx, orgID, groupID)
	if err != nil {
		return nil, err
	}
	sets, err := s.expandGroups(ctx, orgID, []Group{g})
	if err != nil {
		return nil, err
	}
	out := make([]uuid.UUID, 0, len(sets[g.ID]))
	for id := range sets[g.ID] {
		out = append(out, id)
	}
	slices.SortFunc(out, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	return out, nil
}

// GroupHosts lists every host the group's stored selector matches or that
// has an entry in it, each marked by why (the members list). An excluded
// host is listed although it is not a member.
func (s *Service) GroupHosts(ctx context.Context, orgID, groupID uuid.UUID) ([]GroupHost, error) {
	g, err := s.GetGroup(ctx, orgID, groupID)
	if err != nil {
		return nil, err
	}
	return s.groupHosts(ctx, orgID, g.ID, g.Selector)
}

// PreviewGroup is GroupHosts for a selector being typed into a saved
// group's editor: the typed text, held to selector.Parse (empty allowed),
// with the group's saved entries applied.
func (s *Service) PreviewGroup(ctx context.Context, orgID, groupID uuid.UUID, sel string) ([]GroupHost, error) {
	sel = strings.TrimSpace(sel)
	if err := validateSelector(sel); err != nil {
		return nil, err
	}
	if _, err := s.GetGroup(ctx, orgID, groupID); err != nil {
		return nil, err
	}
	return s.groupHosts(ctx, orgID, groupID, sel)
}

func (s *Service) groupHosts(ctx context.Context, orgID, groupID uuid.UUID, sel string) ([]GroupHost, error) {
	ids, err := s.selectorMatches(ctx, orgID, sel)
	if err != nil {
		return nil, err
	}
	entries, err := s.entriesByGroup(ctx, orgID)
	if err != nil {
		return nil, err
	}
	return listedHosts(ids, entries[groupID]), nil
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
