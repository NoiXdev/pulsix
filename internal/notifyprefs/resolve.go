package notifyprefs

import (
	"bytes"
	"slices"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/grouptree"
)

// Rule is one stored cell: a layer, the scope that layer needs (uuid.Nil
// where it needs none) and the value. A missing rule is inherit.
type Rule struct {
	Layer                  Layer
	OrgID, UserID, GroupID uuid.UUID
	Cell                   Cell
	Enabled                bool
}

// GroupRef is a monitoring group a host is in, with the priority that
// decides between groups (higher wins, as for the checks resolver) and its
// parent (uuid.Nil at the top level, backlog 4.1a).
type GroupRef struct {
	ID       uuid.UUID
	Priority int
	ParentID uuid.UUID
}

// Source is the layer an effective value came from; GroupID names the
// group for LayerUserGroup.
type Source struct {
	Layer   Layer
	GroupID uuid.UUID
}

type userOrg struct{ user, org uuid.UUID }

type cells map[Cell]bool

// Prefs is a set of loaded rules, indexed for resolution. Build it once per
// tick or request (NewPrefs) and ask it as often as needed.
type Prefs struct {
	installation cells
	org          map[uuid.UUID]cells
	user         map[uuid.UUID]cells
	userOrg      map[userOrg]cells
	userGroup    map[userOrg]map[uuid.UUID]cells
}

// NewPrefs indexes rules.
func NewPrefs(rules []Rule) *Prefs {
	p := &Prefs{installation: cells{}, org: map[uuid.UUID]cells{}, user: map[uuid.UUID]cells{},
		userOrg: map[userOrg]cells{}, userGroup: map[userOrg]map[uuid.UUID]cells{}}
	put := func(m cells, r Rule) { m[r.Cell] = r.Enabled }
	for _, r := range rules {
		switch r.Layer {
		case LayerInstallation:
			put(p.installation, r)
		case LayerOrg:
			put(into(p.org, r.OrgID), r)
		case LayerUser:
			put(into(p.user, r.UserID), r)
		case LayerUserOrg:
			put(into(p.userOrg, userOrg{r.UserID, r.OrgID}), r)
		case LayerUserGroup:
			k := userOrg{r.UserID, r.OrgID}
			if p.userGroup[k] == nil {
				p.userGroup[k] = map[uuid.UUID]cells{}
			}
			put(into(p.userGroup[k], r.GroupID), r)
		}
	}
	return p
}

func into[K comparable](m map[K]cells, k K) cells {
	if m[k] == nil {
		m[k] = cells{}
	}
	return m[k]
}

// Stored is the value stored at one layer for one scope, and whether a row
// exists there at all (false is inherit).
func (p *Prefs) Stored(layer Layer, user, org, group uuid.UUID, c Cell) (enabled, set bool) {
	var m cells
	switch layer {
	case LayerInstallation:
		m = p.installation
	case LayerOrg:
		m = p.org[org]
	case LayerUser:
		m = p.user[user]
	case LayerUserOrg:
		m = p.userOrg[userOrg{user, org}]
	case LayerUserGroup:
		m = p.userGroup[userOrg{user, org}][group]
	}
	enabled, set = m[c]
	return enabled, set
}

// Effective is the one resolution (plan R5, R6): the most specific layer
// that says something wins — person×group (alert rows, groups non-empty),
// person×org, person, the organization's default, the installation, and
// finally the built-in default. org uuid.Nil skips both organization
// layers (the "all organizations" view). Among groups the person set the
// cell for, the highest priority wins; equal priorities that disagree go
// to on (ties go to notify). A group the person said nothing about is
// silent.
func (p *Prefs) Effective(user, org uuid.UUID, groups []GroupRef, c Cell) (bool, Source) {
	if org != uuid.Nil && c.Event.AlertRow() && len(groups) > 0 {
		if v, g, ok := p.group(user, org, groups, c); ok {
			return v, Source{Layer: LayerUserGroup, GroupID: g}
		}
	}
	if org != uuid.Nil {
		if v, ok := p.userOrg[userOrg{user, org}][c]; ok {
			return v, Source{Layer: LayerUserOrg}
		}
	}
	if v, ok := p.user[user][c]; ok {
		return v, Source{Layer: LayerUser}
	}
	if org != uuid.Nil {
		if v, ok := p.org[org][c]; ok {
			return v, Source{Layer: LayerOrg}
		}
	}
	if v, ok := p.installation[c]; ok {
		return v, Source{Layer: LayerInstallation}
	}
	return Default(c), Source{Layer: LayerInstallation}
}

// group decides among the host's groups. Among the groups the person set
// the cell for, a descendant's value overrides its ancestors' (backlog
// 4.1b, grouptree's step 1); the rest decide by priority. The winning
// group reported is, among the top-priority groups holding the winning
// value, the one with the smallest id, so the answer does not depend on
// the order groups came in.
func (p *Prefs) group(user, org uuid.UUID, groups []GroupRef, c Cell) (bool, uuid.UUID, bool) {
	byGroup := p.userGroup[userOrg{user, org}]
	if len(byGroup) == 0 {
		return false, uuid.Nil, false
	}
	groups = nearestSetting(groups, byGroup, c)
	found, best := false, 0
	for _, g := range groups {
		if _, ok := byGroup[g.ID][c]; ok && (!found || g.Priority > best) {
			found, best = true, g.Priority
		}
	}
	if !found {
		return false, uuid.Nil, false
	}
	value := false
	for _, g := range groups {
		if v, ok := byGroup[g.ID][c]; ok && g.Priority == best && v {
			value = true
		}
	}
	var winner uuid.UUID
	for _, g := range groups {
		v, ok := byGroup[g.ID][c]
		if !ok || g.Priority != best || v != value {
			continue
		}
		if winner == uuid.Nil || bytes.Compare(g.ID[:], winner[:]) < 0 {
			winner = g.ID
		}
	}
	return value, winner, true
}

// nearestSetting keeps the groups that set c and have no descendant among
// them that sets it too.
func nearestSetting(groups []GroupRef, byGroup map[uuid.UUID]cells, c Cell) []GroupRef {
	nodes := make([]grouptree.Node, len(groups))
	var setting []uuid.UUID
	for i, g := range groups {
		nodes[i] = grouptree.Node{ID: g.ID, ParentID: g.ParentID}
		if _, ok := byGroup[g.ID][c]; ok {
			setting = append(setting, g.ID)
		}
	}
	keep, _ := grouptree.New(nodes).DropAncestors(setting)
	out := make([]GroupRef, 0, len(keep))
	for _, g := range groups {
		if slices.Contains(keep, g.ID) {
			out = append(out, g)
		}
	}
	return out
}
