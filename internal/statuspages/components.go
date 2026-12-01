package statuspages

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
)

// ListComponents lists a page's components in order.
func (s *Service) ListComponents(ctx context.Context, orgID, pageID uuid.UUID) ([]Component, error) {
	if _, err := s.store.GetPage(ctx, orgID, pageID); err != nil {
		return nil, err
	}
	return s.store.ListComponents(ctx, orgID, pageID)
}

// CreateComponent adds a component at the end of the page. A host or
// check target must be a server of the organization, a group target a
// monitoring group of it (plan R7, R8).
func (s *Service) CreateComponent(ctx context.Context, orgID, pageID uuid.UUID, in ComponentInput) (Component, error) {
	in, err := normalizeComponent(in)
	if err != nil {
		return Component{}, err
	}
	var out Component
	err = s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.store.LockPage(ctx, orgID, pageID); err != nil {
			return err
		}
		if err := s.checkTarget(ctx, orgID, in.Target); err != nil {
			return err
		}
		n, err := s.store.CountComponents(ctx, orgID, pageID)
		if err != nil {
			return err
		}
		if n >= MaxComponentsPerPage {
			return invalid(fmt.Sprintf("a page has at most %d components", MaxComponentsPerPage))
		}
		out, err = s.store.CreateComponent(ctx, Component{
			ID: s.newID(), OrgID: orgID, PageID: pageID, SectionID: in.SectionID,
			DisplayName: in.DisplayName, Description: in.Description, Target: in.Target,
		})
		return err
	})
	return out, err
}

// UpdateComponent replaces a component's section, names and target.
func (s *Service) UpdateComponent(ctx context.Context, orgID, pageID, id uuid.UUID, in ComponentInput) (Component, error) {
	in, err := normalizeComponent(in)
	if err != nil {
		return Component{}, err
	}
	var out Component
	err = s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.checkTarget(ctx, orgID, in.Target); err != nil {
			return err
		}
		out, err = s.store.UpdateComponent(ctx, Component{
			ID: id, OrgID: orgID, PageID: pageID, SectionID: in.SectionID,
			DisplayName: in.DisplayName, Description: in.Description, Target: in.Target,
		})
		return err
	})
	return out, err
}

// checkTarget holds a target to plan R7 and R8: its host or group exists
// in the organization, and a host is a server.
func (s *Service) checkTarget(ctx context.Context, orgID uuid.UUID, t Target) error {
	if t.Kind == TargetGroup {
		if _, err := s.store.TargetGroup(ctx, orgID, t.GroupID); errors.Is(err, ErrNotFound) {
			return invalid("the monitoring group does not exist")
		} else if err != nil {
			return err
		}
		return nil
	}
	name, server, err := s.store.TargetHost(ctx, orgID, t.HostID)
	if errors.Is(err, ErrNotFound) {
		return invalid("the host does not exist")
	}
	if err != nil {
		return err
	}
	if !server {
		return invalid(fmt.Sprintf("only servers can be shown on a status page: %s is a client device, which is off by design at times", name))
	}
	return nil
}

// DeleteComponent removes a component from its page.
func (s *Service) DeleteComponent(ctx context.Context, orgID, pageID, id uuid.UUID) (Component, error) {
	c, err := s.store.GetComponent(ctx, orgID, pageID, id)
	if err != nil {
		return Component{}, err
	}
	return c, s.store.DeleteComponent(ctx, orgID, pageID, id)
}

// ReorderComponents puts the page's components in the order of ids, which
// must name every component of the page exactly once (plan R5).
func (s *Service) ReorderComponents(ctx context.Context, orgID, pageID uuid.UUID, ids []uuid.UUID) ([]Component, error) {
	var out []Component
	err := s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.store.LockPage(ctx, orgID, pageID); err != nil {
			return err
		}
		list, err := s.store.ListComponents(ctx, orgID, pageID)
		if err != nil {
			return err
		}
		current := make([]uuid.UUID, len(list))
		for i, c := range list {
			current[i] = c.ID
		}
		if !sameSet(current, ids) {
			return ErrConflict
		}
		for i, id := range ids {
			if err := s.store.SetComponentPosition(ctx, orgID, pageID, id, i); err != nil {
				return err
			}
		}
		out, err = s.store.ListComponents(ctx, orgID, pageID)
		return err
	})
	return out, err
}

// ComponentsForHost lists the components on a host, its own and its
// checks', with their pages: the host page's card.
func (s *Service) ComponentsForHost(ctx context.Context, orgID, hostID uuid.UUID) ([]Placement, error) {
	return s.store.ComponentsForHost(ctx, orgID, hostID)
}

// ComponentsForGroup lists the components on a monitoring group.
func (s *Service) ComponentsForGroup(ctx context.Context, orgID, groupID uuid.UUID) ([]Placement, error) {
	return s.store.ComponentsForGroup(ctx, orgID, groupID)
}

// ComponentState is one component's public state.
type ComponentState struct {
	ID    uuid.UUID
	State State
}

// Preview is what a page would show now: its banner and each component's
// state, in page order.
type Preview struct {
	Overall    State
	Components []ComponentState
}

// Preview evaluates a page's components now, with the same function the
// public page uses, from one read of the page's components.
func (s *Service) Preview(ctx context.Context, orgID, pageID uuid.UUID) (Preview, error) {
	cs, err := s.ListComponents(ctx, orgID, pageID)
	if err != nil {
		return Preview{}, err
	}
	states, err := s.eval.States(ctx, orgID, cs, s.now())
	if err != nil {
		return Preview{}, err
	}
	out := Preview{Components: make([]ComponentState, len(cs))}
	all := make([]State, len(cs))
	for i, c := range cs {
		out.Components[i] = ComponentState{ID: c.ID, State: states[c.ID]}
		all[i] = states[c.ID]
	}
	out.Overall = Overall(all)
	return out, nil
}
