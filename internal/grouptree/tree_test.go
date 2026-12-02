package grouptree_test

import (
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/grouptree"
)

// TestTreeAncestorsDepthSubtree: the walks a group tree answers, with a
// parent outside the given nodes read as the top level.
func TestTreeAncestorsDepthSubtree(t *testing.T) {
	a, b, c, d, orphan, missing := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	tree := grouptree.New([]grouptree.Node{{ID: a}, {ID: b, ParentID: a}, {ID: c, ParentID: b}, {ID: d, ParentID: a}, {ID: orphan, ParentID: missing}})
	if got := tree.Ancestors(c); !slices.Equal(got, []uuid.UUID{b, a}) {
		t.Errorf("ancestors(c) = %v", got)
	}
	if got := tree.Ancestors(orphan); len(got) != 0 {
		t.Errorf("ancestors(orphan) = %v, want none", got)
	}
	if tree.Depth(a) != 1 || tree.Depth(c) != 3 || tree.Depth(orphan) != 1 {
		t.Errorf("depths %d %d %d", tree.Depth(a), tree.Depth(c), tree.Depth(orphan))
	}
	if got := tree.Subtree(a); !slices.Equal(got, []uuid.UUID{a, b, c, d}) {
		t.Errorf("subtree(a) = %v", got)
	}
	if got := tree.Children(a); !slices.Equal(got, []uuid.UUID{b, d}) {
		t.Errorf("children(a) = %v", got)
	}
	if !tree.IsAncestor(a, c) || tree.IsAncestor(c, a) || tree.IsAncestor(a, a) {
		t.Error("IsAncestor")
	}
	if got := tree.Roots(); !slices.Equal(got, []uuid.UUID{a, orphan}) {
		t.Errorf("roots = %v", got)
	}
	if p, ok := tree.Parent(b); !ok || p != a {
		t.Errorf("parent(b) = %v %v", p, ok)
	}
}
