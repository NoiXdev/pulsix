package notifyprefs

import (
	"context"
	"fmt"

	"github.com/google/uuid"
)

// DefaultsView is the defaults matrix of one organization or of the
// installation (backlog 4.44d): every event, a cell per event and
// available kind with the value stored at that layer and what a member who
// set nothing gets there, with its layer.
type DefaultsView struct {
	Kinds  []KindInfo
	Events []Event
	Cells  []CellView
}

// Defaults builds the defaults matrix of org, or of the installation when
// org is uuid.Nil. An organization cell is on, off or inherit; an
// installation cell is on or off (a missing row reads as the built-in
// default, which is what the resolver falls back to). Every event is
// listed: a default applies to every member, and each member is offered
// only the rows their role allows (plan R3).
func (s *Service) Defaults(ctx context.Context, org uuid.UUID) (DefaultsView, error) {
	rules, err := s.store.Defaults(ctx, org)
	if err != nil {
		return DefaultsView{}, fmt.Errorf("read notification defaults: %w", err)
	}
	p := NewPrefs(rules)
	layer := defaultsLayer(org)
	v := DefaultsView{Events: Events()}
	for _, k := range Kinds() {
		v.Kinds = append(v.Kinds, KindInfo{Kind: k, Available: s.Available(k)})
	}
	for _, e := range v.Events {
		for _, k := range s.available {
			c := Cell{e, k}
			eff, src := p.Effective(uuid.Nil, org, nil, c)
			val := ValueInherit
			if on, set := p.Stored(layer, uuid.Nil, org, uuid.Nil, c); set {
				val = valueOf(on)
			} else if layer == LayerInstallation {
				val = valueOf(eff)
			}
			v.Cells = append(v.Cells, CellView{Cell: c, Value: val, Effective: eff, Source: src})
		}
	}
	return v, nil
}

// PutDefault writes one default cell of org, or of the installation when
// org is uuid.Nil, and reports whether the stored value changed. An
// unchanged write stores nothing and is not audited (plan R7); for the
// installation, writing the built-in value over a missing row is
// unchanged too (R12). The cell must be valid and its kind available; the
// installation takes on or off only (plan R5). It sets a default, never a
// lock: a person's own cell still wins.
func (s *Service) PutDefault(ctx context.Context, org uuid.UUID, c Cell, v Value) (bool, error) {
	if err := s.checkCell(c, v); err != nil {
		return false, err
	}
	layer := defaultsLayer(org)
	if layer == LayerInstallation && v == ValueInherit {
		return false, fmt.Errorf("%w: the installation default is on or off", ErrInvalid)
	}
	rules, err := s.store.Defaults(ctx, org)
	if err != nil {
		return false, fmt.Errorf("read notification defaults: %w", err)
	}
	before := ValueInherit
	if on, set := NewPrefs(rules).Stored(layer, uuid.Nil, org, uuid.Nil, c); set {
		before = valueOf(on)
	} else if layer == LayerInstallation {
		// No row: the page shows the built-in value, which is also what
		// the resolver falls back to, so writing it would change nothing.
		before = valueOf(Default(c))
	}
	if before == v {
		return false, nil
	}
	if layer == LayerInstallation {
		err = s.SetInstallationDefault(ctx, c, v == ValueOn)
	} else {
		err = s.SetOrgDefault(ctx, org, c, v)
	}
	if err != nil {
		return false, fmt.Errorf("write notification default: %w", err)
	}
	return true, nil
}

func defaultsLayer(org uuid.UUID) Layer {
	if org == uuid.Nil {
		return LayerInstallation
	}
	return LayerOrg
}
