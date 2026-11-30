package notifyprefs

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
)

// defaultsStore is a fake Store holding rules in memory; only what the
// defaults use is implemented.
type defaultsStore struct {
	Store
	rules []Rule
	puts  int
}

func (f *defaultsStore) Defaults(_ context.Context, org uuid.UUID) ([]Rule, error) {
	var out []Rule
	for _, r := range f.rules {
		if r.Layer == LayerInstallation || (r.Layer == LayerOrg && r.OrgID == org && org != uuid.Nil) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *defaultsStore) Put(_ context.Context, r Rule) error {
	f.puts++
	f.drop(r.Layer, r.OrgID, r.Cell)
	f.rules = append(f.rules, r)
	return nil
}

func (f *defaultsStore) Delete(_ context.Context, layer Layer, org, _, _ uuid.UUID, c Cell) error {
	f.puts++
	f.drop(layer, org, c)
	return nil
}

func (f *defaultsStore) drop(layer Layer, org uuid.UUID, c Cell) {
	kept := f.rules[:0]
	for _, r := range f.rules {
		if r.Layer != layer || r.OrgID != org || r.Cell != c {
			kept = append(kept, r)
		}
	}
	f.rules = kept
}

func cellIn(t *testing.T, v DefaultsView, c Cell) CellView {
	t.Helper()
	for _, cv := range v.Cells {
		if cv.Cell == c {
			return cv
		}
	}
	t.Fatalf("no cell %v", c)
	return CellView{}
}

// TestDefaultsView: an organization cell shows its stored value or
// inherit and resolves over the installation's, then the built-in
// default; an installation cell is never inherit; only available kinds
// have cells, and every event is listed (plan R3–R6).
func TestDefaultsView(t *testing.T) {
	org := uuid.Must(uuid.NewV7())
	runs := Cell{EventRunFailed, KindInApp}
	crit := Cell{EventAlertCritical, KindInApp}
	warn := Cell{EventAlertWarning, KindInApp}
	store := &defaultsStore{rules: []Rule{
		{Layer: LayerInstallation, Cell: runs, Enabled: true},
		{Layer: LayerOrg, OrgID: org, Cell: crit, Enabled: false},
		{Layer: LayerOrg, OrgID: uuid.Must(uuid.NewV7()), Cell: warn, Enabled: true},
	}}
	svc := NewService(store, KindInApp)

	tests := []struct {
		name      string
		org       uuid.UUID
		cell      Cell
		value     Value
		effective bool
		source    Layer
	}{
		{"org stores off over the built-in on", org, crit, ValueOff, false, LayerOrg},
		{"org inherits the installation row", org, runs, ValueInherit, true, LayerInstallation},
		{"org inherits the built-in default", org, warn, ValueInherit, false, LayerInstallation},
		{"installation row", uuid.Nil, runs, ValueOn, true, LayerInstallation},
		{"installation without a row shows the built-in default", uuid.Nil, crit, ValueOn, true, LayerInstallation},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, err := svc.Defaults(context.Background(), tt.org)
			if err != nil {
				t.Fatal(err)
			}
			if len(v.Events) != 7 || len(v.Cells) != 7 || len(v.Kinds) != 3 || !v.Kinds[0].Available || v.Kinds[1].Available {
				t.Fatalf("shape: %d events, %d cells, kinds %+v", len(v.Events), len(v.Cells), v.Kinds)
			}
			c := cellIn(t, v, tt.cell)
			if c.Value != tt.value || c.Effective != tt.effective || c.Source.Layer != tt.source {
				t.Fatalf("cell = %+v", c)
			}
		})
	}
}

// TestPutDefault: a write validates the cell against the catalogue and the
// available kinds, refuses inherit at the installation, and reports
// whether the stored value changed (plan R5, R7).
func TestPutDefault(t *testing.T) {
	org := uuid.Must(uuid.NewV7())
	runs := Cell{EventRunFailed, KindInApp}
	ctx := context.Background()
	store := &defaultsStore{}
	svc := NewService(store, KindInApp)

	for name, tc := range map[string]struct {
		org  uuid.UUID
		cell Cell
		v    Value
		want error
	}{
		"unknown event":               {org, Cell{"nope", KindInApp}, ValueOn, ErrInvalid},
		"unknown kind":                {org, Cell{EventRunFailed, "fax"}, ValueOn, ErrInvalid},
		"unknown value":               {org, runs, "maybe", ErrInvalid},
		"unavailable kind":            {org, Cell{EventRunFailed, KindEmail}, ValueOn, ErrUnavailable},
		"inherit at the installation": {uuid.Nil, runs, ValueInherit, ErrInvalid},
	} {
		if _, err := svc.PutDefault(ctx, tc.org, tc.cell, tc.v); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		}
	}
	if store.puts != 0 {
		t.Fatalf("a refused write reached the store %d times", store.puts)
	}

	steps := []struct {
		org     uuid.UUID
		v       Value
		changed bool
	}{
		{org, ValueInherit, false},
		{org, ValueOn, true},
		{org, ValueOn, false},
		{org, ValueOff, true},
		{org, ValueInherit, true},
		// No installation row: the built-in value (off) is what the
		// page shows, so writing it changes nothing and stores nothing.
		{uuid.Nil, ValueOff, false},
		{uuid.Nil, ValueOn, true},
		{uuid.Nil, ValueOn, false},
		{uuid.Nil, ValueOff, true},
	}
	for i, st := range steps {
		changed, err := svc.PutDefault(ctx, st.org, runs, st.v)
		if err != nil || changed != st.changed {
			t.Fatalf("step %d (%v): changed = %v, err = %v", i, st.v, changed, err)
		}
	}
	if store.puts != 5 {
		t.Fatalf("store writes = %d, want 5 (no-ops skipped, the built-in value included)", store.puts)
	}
}

// TestDefaultsViewWithEmail (4.44b with 4.44d): with e-mail delivered,
// both layers list an e-mail cell per event beside in app, every e-mail
// default resolves to off (the organization's as inherit, the
// installation's as off), and the kind says whether it is ready, as on
// the person's page.
func TestDefaultsViewWithEmail(t *testing.T) {
	org := uuid.Must(uuid.NewV7())
	svc := NewService(&defaultsStore{}, KindInApp, KindEmail)
	ready := false
	svc.SetReadiness(KindEmail, ReadinessFunc(func(context.Context) (bool, error) { return ready, nil }))
	for _, tc := range []struct {
		name  string
		org   uuid.UUID
		value Value
	}{{"organization", org, ValueInherit}, {"installation", uuid.Nil, ValueOff}} {
		t.Run(tc.name, func(t *testing.T) {
			for _, r := range []bool{false, true} {
				ready = r
				v, err := svc.Defaults(context.Background(), tc.org)
				if err != nil {
					t.Fatal(err)
				}
				if len(v.Cells) != 14 {
					t.Fatalf("cells = %d, want 7 events × 2 kinds", len(v.Cells))
				}
				for _, k := range v.Kinds {
					if k.Kind == KindEmail && (!k.Available || k.Ready != r) {
						t.Fatalf("e-mail kind = %+v with ready %v", k, r)
					}
				}
				for _, e := range Events() {
					c := cellIn(t, v, Cell{e, KindEmail})
					if c.Value != tc.value || c.Effective || c.Source.Layer != LayerInstallation {
						t.Fatalf("e-mail %s = %+v", e, c)
					}
				}
			}
		})
	}
}
