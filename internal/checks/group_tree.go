package checks

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/grouptree"
)

// MaxGroupDepth is how deep monitoring groups nest (backlog 4.1a, plan R2):
// a top-level group has depth 1. Migration 00168's tree guard enforces the
// same bound.
const MaxGroupDepth = 5

// hostSet is a set of host ids.
type hostSet = map[uuid.UUID]struct{}

// treeOf is groups' tree.
func treeOf(groups []Group) grouptree.Tree {
	nodes := make([]grouptree.Node, len(groups))
	for i, g := range groups {
		nodes[i] = grouptree.Node{ID: g.ID}
		if g.ParentID != nil {
			nodes[i].ParentID = *g.ParentID
		}
	}
	return grouptree.New(nodes)
}

// GroupPlace is where a group sits in its organization's tree: its depth
// (1 at the top level) and its ancestors' names, root first.
type GroupPlace struct {
	Depth int
	Path  []string
}

// PlaceGroups places every group of one organization's list.
func PlaceGroups(groups []Group) map[uuid.UUID]GroupPlace {
	tree := treeOf(groups)
	names := make(map[uuid.UUID]string, len(groups))
	for _, g := range groups {
		names[g.ID] = g.Name
	}
	out := make(map[uuid.UUID]GroupPlace, len(groups))
	for _, g := range groups {
		anc := tree.Ancestors(g.ID)
		path := make([]string, len(anc))
		for i, a := range anc {
			path[len(anc)-1-i] = names[a]
		}
		out[g.ID] = GroupPlace{Depth: len(anc) + 1, Path: path}
	}
	return out
}

// treeMembership is the spec's membership along the tree:
//
//	direct(G)  = (selector(G) ∪ added(G)) [∩ direct(parent) if within_parent]
//	             − excluded(G) − excluded(any ancestor of G)
//	members(G) = direct(G) ∪ members of each child
//
// via names, for each member that is not direct, the first child (in the
// groups' order, by name) whose members hold it.
//
// selected and entries are what the membership was computed from — each
// group's selector matches and manual entries — kept so the members list
// can say why a host is listed without reading them again.
type treeMembership struct {
	direct   map[uuid.UUID]hostSet
	members  map[uuid.UUID]hostSet
	via      map[uuid.UUID]map[uuid.UUID]uuid.UUID
	selected map[uuid.UUID][]uuid.UUID
	entries  map[uuid.UUID][]GroupMember
}

// membershipOf computes treeMembership for groups (a closed set: every
// group's ancestors are in it) from each group's selector matches and its
// manual entries. Groups a cycle would leave unreachable from a root get
// empty sets; the database refuses cycles.
func membershipOf(groups []Group, selected map[uuid.UUID][]uuid.UUID, entries map[uuid.UUID][]GroupMember) treeMembership {
	tree := treeOf(groups)
	byID := make(map[uuid.UUID]Group, len(groups))
	for _, g := range groups {
		byID[g.ID] = g
	}
	m := treeMembership{
		direct:   make(map[uuid.UUID]hostSet, len(groups)),
		members:  make(map[uuid.UUID]hostSet, len(groups)),
		via:      make(map[uuid.UUID]map[uuid.UUID]uuid.UUID, len(groups)),
		selected: selected,
		entries:  entries,
	}
	excludedAbove := map[uuid.UUID]hostSet{}
	var down func(id uuid.UUID)
	down = func(id uuid.UUID) {
		g := byID[id]
		excl := hostSet{}
		if p, ok := tree.Parent(id); ok {
			for h := range excludedAbove[p] {
				excl[h] = struct{}{}
			}
		}
		for _, e := range entries[id] {
			if e.Mode == MemberExcluded {
				excl[e.HostID] = struct{}{}
			}
		}
		excludedAbove[id] = excl
		own := memberSet(selected[id], entries[id])
		direct := make(hostSet, len(own))
		parent, hasParent := tree.Parent(id)
		for h := range own {
			if _, out := excl[h]; out {
				continue
			}
			if hasParent && g.Mode != ModeIndependent {
				if _, in := m.direct[parent][h]; !in {
					continue
				}
			}
			direct[h] = struct{}{}
		}
		m.direct[id] = direct
		for _, c := range tree.Children(id) {
			down(c)
		}
		members := make(hostSet, len(direct))
		for h := range direct {
			members[h] = struct{}{}
		}
		via := map[uuid.UUID]uuid.UUID{}
		for _, c := range tree.Children(id) {
			for h := range m.members[c] {
				if _, ok := members[h]; ok {
					continue
				}
				members[h] = struct{}{}
				via[h] = c
			}
		}
		m.members[id], m.via[id] = members, via
	}
	for _, r := range tree.Roots() {
		down(r)
	}
	for _, g := range groups {
		if _, done := m.members[g.ID]; !done {
			m.direct[g.ID], m.members[g.ID] = hostSet{}, hostSet{}
		}
	}
	return m
}

// closureOf is the groups id's membership needs: its ancestors, itself and
// its subtree (whose ancestors are all among them).
func closureOf(groups []Group, id uuid.UUID) []Group {
	tree := treeOf(groups)
	want := map[uuid.UUID]bool{}
	for _, a := range tree.Ancestors(id) {
		want[a] = true
	}
	for _, d := range tree.Subtree(id) {
		want[d] = true
	}
	out := make([]Group, 0, len(want))
	for _, g := range groups {
		if want[g.ID] {
			out = append(out, g)
		}
	}
	return out
}

// normalizePlace validates a group's place in the tree against the
// organization's groups (spec "API, assistant and permissions"): a mode
// only with a parent (within_parent by default), a parent of the same
// organization, no cycle, no depth over MaxGroupDepth. id is the group
// being written (uuid.Nil for a new one).
func normalizePlace(groups []Group, id uuid.UUID, parent *uuid.UUID, mode MembershipMode) (MembershipMode, error) {
	if parent == nil {
		if mode != ModeNone {
			return "", fmt.Errorf("%w: a membership mode needs a parent group", ErrInvalidInput)
		}
		return ModeNone, nil
	}
	switch mode {
	case ModeNone:
		mode = ModeWithinParent
	case ModeWithinParent, ModeIndependent:
	default:
		return "", fmt.Errorf("%w: membership_mode must be within_parent or independent", ErrInvalidInput)
	}
	known := false
	for _, g := range groups {
		if g.ID == *parent {
			known = true
			break
		}
	}
	if !known {
		return "", fmt.Errorf("%w: the parent group is not a monitoring group of this organization", ErrInvalidInput)
	}
	tree := treeOf(groups)
	if *parent == id || (id != uuid.Nil && tree.IsAncestor(id, *parent)) {
		return "", fmt.Errorf("%w: a monitoring group cannot hang under itself or one of its descendants", ErrInvalidInput)
	}
	height := 0
	if id != uuid.Nil {
		for _, d := range tree.Subtree(id) {
			if h := len(tree.Ancestors(d)) - len(tree.Ancestors(id)); h > height {
				height = h
			}
		}
	}
	if tree.Depth(*parent)+1+height > MaxGroupDepth {
		return "", fmt.Errorf("%w: monitoring groups nest at most %d levels deep", ErrInvalidInput, MaxGroupDepth)
	}
	return mode, nil
}

// GroupPaths maps each of orgID's groups to its full path, root first and
// ending with the group itself (plan R19): how effective answers name an
// origin.
func (s *Service) GroupPaths(ctx context.Context, orgID uuid.UUID) (map[uuid.UUID][]string, error) {
	groups, err := s.store.List(ctx, orgID)
	if err != nil {
		return nil, err
	}
	places := PlaceGroups(groups)
	out := make(map[uuid.UUID][]string, len(groups))
	for _, g := range groups {
		out[g.ID] = append(slices.Clone(places[g.ID].Path), g.Name)
	}
	return out, nil
}

// ChildGroups lists the ids of the group's children: the groups a delete
// of it moves up a level (migration 00168).
func (s *Service) ChildGroups(ctx context.Context, orgID, id uuid.UUID) ([]uuid.UUID, error) {
	groups, err := s.store.List(ctx, orgID)
	if err != nil {
		return nil, err
	}
	return treeOf(groups).Children(id), nil
}
