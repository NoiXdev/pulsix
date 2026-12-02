package checks_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// treeWorld is one organization with a store to build group trees in.
type treeWorld struct {
	t   *testing.T
	d   *db.DB
	org uuid.UUID
	st  *checks.SQLStore
}

func newTreeWorld(t *testing.T, d *db.DB, slug string) *treeWorld {
	t.Helper()
	return &treeWorld{t: t, d: d, org: seedOrg(t, d, slug), st: checks.NewSQLStore(d)}
}

// group creates a group under parent (nil for top level), within_parent
// when it has one.
func (w *treeWorld) group(name string, parent *uuid.UUID) checks.Group {
	w.t.Helper()
	g := checks.Group{ID: uuid.Must(uuid.NewV7()), OrgID: w.org, Name: name, ParentID: parent}
	if parent != nil {
		g.Mode = checks.ModeWithinParent
	}
	out, err := w.st.Create(db.WithOrgScope(ctx, w.org), g)
	if err != nil {
		w.t.Fatalf("create %s: %v", name, err)
	}
	return out
}

func (w *treeWorld) move(g checks.Group, parent *uuid.UUID) error {
	g.ParentID, g.Mode = parent, checks.ModeNone
	if parent != nil {
		g.Mode = checks.ModeIndependent
	}
	_, err := w.st.Update(db.WithOrgScope(ctx, w.org), g)
	return err
}

func (w *treeWorld) get(id uuid.UUID) (checks.Group, bool) {
	w.t.Helper()
	list, err := w.st.List(db.WithOrgScope(ctx, w.org), w.org)
	if err != nil {
		w.t.Fatal(err)
	}
	for _, g := range list {
		if g.ID == id {
			return g, true
		}
	}
	return checks.Group{}, false
}

// TestTreeTriggerRefusesCycleAndDepth (backlog 4.1a, R4): the database
// refuses a group under itself, under its own descendant, and any tree
// deeper than five levels — by insert and by moving a subtree.
func TestTreeTriggerRefusesCycleAndDepth(t *testing.T) {
	d := testdb.Open(t)
	w := newTreeWorld(t, d, "tree-guard")
	a := w.group("a", nil)
	b := w.group("b", &a.ID)
	c := w.group("c", &b.ID)
	dd := w.group("d", &c.ID)
	e := w.group("e", &dd.ID) // depth 5

	for name, err := range map[string]error{
		"self":               w.move(a, &a.ID),
		"under a descendant": w.move(a, &e.ID),
	} {
		if !errors.Is(err, checks.ErrInvalidInput) {
			t.Errorf("%s: err = %v, want ErrInvalidInput", name, err)
		}
	}
	_, err := w.st.Create(db.WithOrgScope(ctx, w.org), checks.Group{ID: uuid.Must(uuid.NewV7()), OrgID: w.org, Name: "f", ParentID: &e.ID, Mode: checks.ModeIndependent})
	if !errors.Is(err, checks.ErrInvalidInput) {
		t.Errorf("sixth level insert: err = %v, want ErrInvalidInput", err)
	}
	// Moving the subtree c-d-e (height 3) under a two-level branch makes
	// six levels.
	x := w.group("x", nil)
	y := w.group("y", &x.ID)
	z := w.group("z", &y.ID)
	if err := w.move(c, &z.ID); !errors.Is(err, checks.ErrInvalidInput) {
		t.Errorf("subtree move to six levels: err = %v, want ErrInvalidInput", err)
	}
	if err := w.move(c, &y.ID); err != nil {
		t.Errorf("subtree move to five levels: %v", err)
	}
}

// TestModeRequiresParent: a mode without a parent, and a parent without a
// mode, are refused by the table's check.
func TestModeRequiresParent(t *testing.T) {
	d := testdb.Open(t)
	w := newTreeWorld(t, d, "tree-mode")
	a := w.group("a", nil)
	scoped := db.WithOrgScope(ctx, w.org)
	if _, err := w.st.Create(scoped, checks.Group{ID: uuid.Must(uuid.NewV7()), OrgID: w.org, Name: "m", Mode: checks.ModeIndependent}); !errors.Is(err, checks.ErrInvalidInput) {
		t.Errorf("mode without parent: %v", err)
	}
	if _, err := w.st.Create(scoped, checks.Group{ID: uuid.Must(uuid.NewV7()), OrgID: w.org, Name: "p", ParentID: &a.ID}); !errors.Is(err, checks.ErrInvalidInput) {
		t.Errorf("parent without mode: %v", err)
	}
	other := newTreeWorld(t, d, "tree-mode-other")
	foreign := other.group("foreign", nil)
	if _, err := w.st.Create(scoped, checks.Group{ID: uuid.Must(uuid.NewV7()), OrgID: w.org, Name: "f", ParentID: &foreign.ID, Mode: checks.ModeIndependent}); !errors.Is(err, checks.ErrInvalidInput) {
		t.Errorf("another organization's parent: %v", err)
	}
}

// TestTreeTriggerRefusesConcurrentCycle (R4): two transactions each moving
// one group under the other cannot both commit — the second waits for the
// first's lock and then sees its parent.
func TestTreeTriggerRefusesConcurrentCycle(t *testing.T) {
	d := testdb.Open(t)
	w := newTreeWorld(t, d, "tree-race")
	a := w.group("a", nil)
	b := w.group("b", nil)

	tx1, err := d.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx1.Rollback(ctx) //nolint:errcheck // no-op once committed
	if _, err := tx1.Exec(ctx, `UPDATE monitoring_groups SET parent_id = $1, membership_mode = 'independent' WHERE id = $2`, b.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	second := make(chan error, 1)
	go func() {
		tx2, err := d.Pool().Begin(ctx)
		if err != nil {
			second <- err
			return
		}
		defer tx2.Rollback(ctx) //nolint:errcheck // no-op once committed
		if _, err := tx2.Exec(ctx, `UPDATE monitoring_groups SET parent_id = $1, membership_mode = 'independent' WHERE id = $2`, a.ID, b.ID); err != nil {
			second <- err
			return
		}
		second <- tx2.Commit(ctx)
	}()
	select {
	case err := <-second:
		t.Fatalf("second transaction finished before the first committed: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx1.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-second; db.ConstraintName(err) != "monitoring_groups_tree" {
		t.Fatalf("second transaction = %v, want the tree guard's refusal", err)
	}
}

// TestDeleteReparentsChildren (R3, R21): deleting a group moves its
// children to its parent keeping their mode, or to the top level clearing
// it — through plain SQL as an older manager deletes, through a statement
// that deletes a group and its parent together, and an organization's
// delete still succeeds.
func TestDeleteReparentsChildren(t *testing.T) {
	d := testdb.Open(t)
	w := newTreeWorld(t, d, "tree-reparent")
	root := w.group("root", nil)
	mid := w.group("mid", &root.ID)
	leaf := w.group("leaf", &mid.ID)
	if _, err := d.Pool().Exec(ctx, `DELETE FROM monitoring_groups WHERE id = $1`, mid.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := w.get(leaf.ID)
	if got.ParentID == nil || *got.ParentID != root.ID || got.Mode != checks.ModeWithinParent {
		t.Fatalf("leaf after mid's delete = %+v, want under root, within_parent", got)
	}
	if err := w.st.Delete(db.WithOrgScope(ctx, w.org), w.org, root.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = w.get(leaf.ID)
	if got.ParentID != nil || got.Mode != checks.ModeNone {
		t.Fatalf("leaf after root's delete = %+v, want top level without a mode", got)
	}

	// A group and its parent deleted in one statement: the survivor moves
	// to the nearest surviving ancestor.
	a := w.group("a", nil)
	b := w.group("b", &a.ID)
	c := w.group("c", &b.ID)
	x := w.group("x", &c.ID)
	if _, err := d.Pool().Exec(ctx, `DELETE FROM monitoring_groups WHERE id = ANY($1)`, []uuid.UUID{b.ID, c.ID}); err != nil {
		t.Fatal(err)
	}
	got, _ = w.get(x.ID)
	if got.ParentID == nil || *got.ParentID != a.ID {
		t.Fatalf("x after b and c deleted together = %+v, want under a", got)
	}

	if _, err := d.Pool().Exec(ctx, `DELETE FROM organizations WHERE id = $1`, w.org); err != nil {
		t.Fatalf("organization delete with a group tree: %v", err)
	}
}
