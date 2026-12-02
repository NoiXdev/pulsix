// Package grouptree is the tree of an organization's monitoring groups
// (backlog 4.1a) and the one precedence procedure among nested groups
// (backlog 4.1b, spec 2026-12-02 "Precedence among the groups that define
// the same tuple or key"). The check definition resolver (internal/checks),
// the rule resolver (internal/rules) and personal notification preferences
// (internal/notifyprefs) all decide through it, so the mirrors those
// packages used to keep cannot drift. It is pure: no IO, no clock.
package grouptree

import "github.com/google/uuid"

// Node is one group: its id and its parent's (uuid.Nil at the top level).
type Node struct {
	ID, ParentID uuid.UUID
}

// Tree answers walks over a set of groups. A parent that is not among the
// nodes reads as the top level, so a partial set (the groups one host is
// in) is a valid tree. The zero Tree has no nodes.
type Tree struct {
	parent   map[uuid.UUID]uuid.UUID
	children map[uuid.UUID][]uuid.UUID
	order    []uuid.UUID
}

// New builds the tree; children keep the order of nodes.
func New(nodes []Node) Tree {
	t := Tree{parent: make(map[uuid.UUID]uuid.UUID, len(nodes)), children: map[uuid.UUID][]uuid.UUID{}, order: make([]uuid.UUID, 0, len(nodes))}
	for _, n := range nodes {
		t.parent[n.ID] = n.ParentID
		t.order = append(t.order, n.ID)
	}
	for _, n := range nodes {
		if _, ok := t.parent[n.ParentID]; ok && n.ParentID != uuid.Nil {
			t.children[n.ParentID] = append(t.children[n.ParentID], n.ID)
		}
	}
	return t
}

// Has reports whether id is one of the tree's nodes.
func (t Tree) Has(id uuid.UUID) bool {
	_, ok := t.parent[id]
	return ok
}

// Parent is id's parent within the tree; false at the top level.
func (t Tree) Parent(id uuid.UUID) (uuid.UUID, bool) {
	p, ok := t.parent[id]
	if !ok || p == uuid.Nil {
		return uuid.Nil, false
	}
	if _, known := t.parent[p]; !known {
		return uuid.Nil, false
	}
	return p, true
}

// Ancestors lists id's ancestors, nearest first. The walk is bounded by
// the number of nodes, so a cycle the database would refuse cannot hang it.
func (t Tree) Ancestors(id uuid.UUID) []uuid.UUID {
	var out []uuid.UUID
	cur := id
	for range len(t.order) {
		p, ok := t.Parent(cur)
		if !ok || p == id {
			break
		}
		out = append(out, p)
		cur = p
	}
	return out
}

// Depth is 1 for a top-level group, 2 for its child, and so on.
func (t Tree) Depth(id uuid.UUID) int { return len(t.Ancestors(id)) + 1 }

// Children lists id's children in node order.
func (t Tree) Children(id uuid.UUID) []uuid.UUID { return t.children[id] }

// Subtree is id and every descendant, depth first, children in node order.
func (t Tree) Subtree(id uuid.UUID) []uuid.UUID {
	out := []uuid.UUID{id}
	seen := map[uuid.UUID]bool{id: true}
	var walk func(uuid.UUID)
	walk = func(n uuid.UUID) {
		for _, c := range t.children[n] {
			if seen[c] {
				continue
			}
			seen[c] = true
			out = append(out, c)
			walk(c)
		}
	}
	walk(id)
	return out
}

// IsAncestor reports whether a is a proper ancestor of d.
func (t Tree) IsAncestor(a, d uuid.UUID) bool {
	for _, x := range t.Ancestors(d) {
		if x == a {
			return true
		}
	}
	return false
}

// Roots lists the top-level groups in node order.
func (t Tree) Roots() []uuid.UUID {
	var out []uuid.UUID
	for _, id := range t.order {
		if _, ok := t.Parent(id); !ok {
			out = append(out, id)
		}
	}
	return out
}
