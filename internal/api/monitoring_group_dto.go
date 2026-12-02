package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
)

// The monitoring group routes' shapes (monitoring_group_handlers.go): the
// group answer with its place in the tree, the write body with its
// tri-state parent and mode, and the lookups the answers name hosts and
// groups by.

type monitoringGroupDTO struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Selector string `json:"selector"`
	Priority int    `json:"priority" doc:"Higher wins when two groups that are not ancestor and descendant of each other bind the same check key or rule to one host; an older group breaks a tie. A descendant group always overrides its ancestors"`
	// The group's place in the tree (backlog 4.1a).
	ParentID       *string   `json:"parent_id,omitempty" doc:"The parent group; absent for a top-level group"`
	MembershipMode string    `json:"membership_mode,omitempty" enum:"within_parent,independent" doc:"Only with a parent. within_parent: the selector and added hosts count only for hosts that are direct members of the parent; independent: they decide on their own. Either way a member of this group is a member of every ancestor"`
	Depth          int       `json:"depth" doc:"1 for a top-level group, 2 for its child, up to 5"`
	Path           []string  `json:"path" doc:"The ancestors' names, root first; empty for a top-level group"`
	MemberCount    int       `json:"member_count" doc:"The group's members, its descendant groups' members included"`
	DirectCount    int       `json:"direct_count" doc:"The group's own members: its selector's matches and added hosts (filtered by the parent when within_parent), minus the excluded ones"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// monitoringGroupBody carries no constraints of its own for the same
// reason checkDefinitionBody does not: internal/checks validates the name,
// the priority range and the selector (by parsing it), and its message is
// the one an operator can act on.
type monitoringGroupBody struct {
	Name           string                 `json:"name"`
	Selector       string                 `json:"selector" doc:"A host-tag selector expression, e.g. role = web and env != dev; empty for a group of added hosts only, or a folder for child groups"`
	Priority       int                    `json:"priority,omitempty"`
	ParentID       optionalNullableString `json:"parent_id,omitempty" doc:"The parent group, in the same organization. null (or empty) for a top-level group. Omitted: top level on create, the stored parent kept on update, so a client that knows nothing of nesting never moves a group. A group cannot hang under itself or one of its descendants, and groups nest at most 5 levels deep"`
	MembershipMode optionalNullableString `json:"membership_mode,omitempty" enum:"within_parent,independent" doc:"Only with a parent. null: the default, within_parent. Omitted: the default on create, the stored mode kept on update (cleared when the group ends up at the top level)"`
}

// optionalNullableString is a request field that tells an omitted field
// (Sent false) from an explicit null (Null true) from a string, the
// string counterpart of optionalNullableInt.
type optionalNullableString struct {
	Sent  bool
	Null  bool
	Value string
}

// UnmarshalJSON implements json.Unmarshaler; encoding/json calls it for
// a present field only, null included.
func (o *optionalNullableString) UnmarshalJSON(b []byte) error {
	o.Sent = true
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		o.Null = true
		return nil
	}
	return json.Unmarshal(b, &o.Value)
}

// Schema implements huma.SchemaProvider: a nullable string.
func (o optionalNullableString) Schema(r huma.Registry) *huma.Schema {
	s := r.Schema(reflect.TypeOf(o.Value), true, "")
	s.Nullable = true
	return s
}

// groupInput decodes the body into the service's input. On an update an
// omitted parent or mode keeps the stored one (pre-review ruling 2); an
// explicit null (or an empty parent) is the top level, or the default
// mode.
func (b monitoringGroupBody) groupInput(update bool) (checks.GroupInput, error) {
	in := checks.GroupInput{Name: b.Name, Selector: b.Selector, Priority: b.Priority}
	switch {
	case !b.ParentID.Sent:
		in.KeepParent = update
	case !b.ParentID.Null && b.ParentID.Value != "":
		parent, err := parseUUID(b.ParentID.Value, "parent group id")
		if err != nil {
			return checks.GroupInput{}, err
		}
		in.ParentID = &parent
	}
	switch {
	case !b.MembershipMode.Sent:
		in.KeepMode = update
	case !b.MembershipMode.Null:
		in.Mode = checks.MembershipMode(b.MembershipMode.Value)
	}
	return in, nil
}

type monitoringGroupCreateInput struct {
	Org  string `path:"org"`
	Body monitoringGroupBody
}

type monitoringGroupUpdateInput struct {
	Org  string `path:"org"`
	ID   string `path:"id"`
	Body monitoringGroupBody
}

type monitoringGroupListOutput struct {
	Body struct {
		Groups []monitoringGroupDTO `json:"groups"`
	}
}

type monitoringGroupOutput struct {
	Body struct {
		Group monitoringGroupDTO `json:"group"`
	}
}

type monitoringGroupPreviewInput struct {
	Org  string `path:"org"`
	Body struct {
		Selector       string                 `json:"selector" doc:"The selector to resolve; nothing is saved. Empty matches no host"`
		GroupID        string                 `json:"group_id,omitempty" doc:"A saved group whose added and excluded hosts and child groups are applied to the selector (its editor's preview)"`
		ParentID       optionalNullableString `json:"parent_id,omitempty" doc:"The parent the group would be saved under; null (or empty) for the top level. Omitted: the saved parent of group_id, or the top level for a new group, as an update reads it. With group_id or a parent the answer is the group as it would be saved in the tree"`
		MembershipMode optionalNullableString `json:"membership_mode,omitempty" enum:"within_parent,independent" doc:"Only with a parent. null: within_parent. Omitted: the saved mode of group_id, or within_parent"`
	}
}

// The preview's hosts are groupHostDTO (monitoring_group_member_handlers.go),
// deliberately narrower than hostDTO: the group editor needs to recognise
// what it matched (and notice a host that is not monitored, whose checks
// would never actually run), not render the host list a second time.
type monitoringGroupPreviewOutput = groupMembersOutput

// groupTreeView is what a group's answer needs beside the group itself:
// its place in the tree and its counts.
type groupTreeView struct {
	places map[uuid.UUID]checks.GroupPlace
	counts map[uuid.UUID]checks.GroupCount
}

// loadGroupTreeView reads the organization's groups' places and counts.
func loadGroupTreeView(ctx context.Context, deps Deps, orgID uuid.UUID) (groupTreeView, error) {
	groups, err := deps.Checks.ListGroups(ctx, orgID)
	if err != nil {
		return groupTreeView{}, err
	}
	counts, err := deps.Checks.GroupCounts(ctx, orgID)
	if err != nil {
		return groupTreeView{}, err
	}
	return groupTreeView{places: checks.PlaceGroups(groups), counts: counts}, nil
}

func toMonitoringGroupDTO(g checks.Group, v groupTreeView) monitoringGroupDTO {
	place := v.places[g.ID]
	if place.Depth == 0 {
		place.Depth = 1
	}
	if place.Path == nil {
		place.Path = []string{}
	}
	dto := monitoringGroupDTO{
		ID: g.ID.String(), Name: g.Name, Selector: g.Selector, Priority: g.Priority,
		MembershipMode: string(g.Mode), Depth: place.Depth, Path: place.Path,
		MemberCount: v.counts[g.ID].Members, DirectCount: v.counts[g.ID].Direct,
		CreatedAt: g.CreatedAt, UpdatedAt: g.UpdatedAt,
	}
	if g.ParentID != nil {
		p := g.ParentID.String()
		dto.ParentID = &p
	}
	return dto
}

// monitoringGroupAnswer answers one group after a read or a write.
func monitoringGroupAnswer(ctx context.Context, deps Deps, g checks.Group) (*monitoringGroupOutput, error) {
	view, err := loadGroupTreeView(ctx, deps, g.OrgID)
	if err != nil {
		return nil, mapChecksErr(ctx, err)
	}
	out := &monitoringGroupOutput{}
	out.Body.Group = toMonitoringGroupDTO(g, view)
	return out, nil
}

// placeSummary names a group's parent for an audit summary.
func placeSummary(ctx context.Context, deps Deps, g checks.Group) string {
	if g.ParentID == nil {
		return ""
	}
	parent, err := deps.Checks.GetGroup(ctx, g.OrgID, *g.ParentID)
	if err != nil {
		return ""
	}
	return fmt.Sprintf(" under %q (%s)", parent.Name, strings.ReplaceAll(string(g.Mode), "_", " "))
}

// hostsByID indexes the organization's hosts for the preview's own
// rendering. One list read, not one lookup per match.
func hostsByID(ctx context.Context, deps Deps, orgID uuid.UUID) (map[uuid.UUID]hostSummary, error) {
	all, err := deps.Hosts.ListAllHosts(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("list hosts: %w", err)
	}
	byID := make(map[uuid.UUID]hostSummary, len(all))
	for _, h := range all {
		byID[h.ID] = hostSummary{Name: h.Name, Monitored: h.Monitored}
	}
	return byID, nil
}

// hostSummary is the slice of a host the check routes need: its name, and
// whether checks run on it at all.
type hostSummary struct {
	Name      string
	Monitored bool
}

// auditSelector is a group's selector as an audit summary names it: an
// empty one is a group of manually added hosts only (backlog 4.1).
func auditSelector(sel string) string {
	if sel == "" {
		return "manual members only"
	}
	return sel
}

// groupNamesByID maps the organization's group ids to their names.
func groupNamesByID(ctx context.Context, deps Deps, orgID uuid.UUID) (map[uuid.UUID]string, error) {
	groups, err := deps.Checks.ListGroups(ctx, orgID)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]string, len(groups))
	for _, g := range groups {
		out[g.ID] = g.Name
	}
	return out, nil
}
