package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// The Monitoring groups page (v0.3b-1, spec "API and permissions"): a
// named, saved host-tag selector with a priority, used to bind check
// definitions to a set of hosts at once. Same permissions as the
// definitions themselves (check_handlers.go): a viewer reads, an operator
// writes.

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

// registerMonitoringGroupRoutes wires the monitoring group surface,
// including the editor's live preview.
func registerMonitoringGroupRoutes(hapi huma.API, deps Deps) {
	huma.Get(hapi, "/api/v1/orgs/{org}/monitoring-groups", func(ctx context.Context, in *checkOrgInput) (*monitoringGroupListOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermChecksRead)
		if err != nil {
			return nil, err
		}
		list, err := deps.Checks.ListGroups(ctx, scope.OrgID)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		view, err := loadGroupTreeView(ctx, deps, scope.OrgID)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		out := &monitoringGroupListOutput{}
		out.Body.Groups = make([]monitoringGroupDTO, len(list))
		for i, g := range list {
			out.Body.Groups[i] = toMonitoringGroupDTO(g, view)
		}
		return out, nil
	})

	huma.Get(hapi, "/api/v1/orgs/{org}/monitoring-groups/{id}", func(ctx context.Context, in *checkIDInput) (*monitoringGroupOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermChecksRead)
		if err != nil {
			return nil, err
		}
		id, err := parseUUID(in.ID, "monitoring group id")
		if err != nil {
			return nil, err
		}
		g, err := deps.Checks.GetGroup(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		return monitoringGroupAnswer(ctx, deps, g)
	})

	huma.Post(hapi, "/api/v1/orgs/{org}/monitoring-groups", func(ctx context.Context, in *monitoringGroupCreateInput) (*monitoringGroupOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermChecksWrite)
		if err != nil {
			return nil, err
		}
		input, err := in.Body.groupInput(false)
		if err != nil {
			return nil, err
		}
		g, err := deps.Checks.CreateGroup(ctx, scope.OrgID, input)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		setAuditObject(ctx, g.ID.String(), fmt.Sprintf("created monitoring group %q (%s)%s", g.Name, auditSelector(g.Selector), placeSummary(ctx, deps, g)))
		// No push: a group nothing is bound to yet cannot change any
		// host's resolved set, whatever its selector matches. The write
		// that binds a definition to it is what pushes — the same rule
		// checks.Service.AffectedHostsForGroup applies for update and
		// delete, stated there rather than here. Nor does a new child
		// group: it brings no definition, and the hosts it adds to its
		// ancestors are pushed when one binds there.
		return monitoringGroupAnswer(ctx, deps, g)
	}, func(o *huma.Operation) { o.DefaultStatus = http.StatusCreated }, withAudit("createMonitoringGroup", "monitoring_group"))

	huma.Put(hapi, "/api/v1/orgs/{org}/monitoring-groups/{id}", func(ctx context.Context, in *monitoringGroupUpdateInput) (*monitoringGroupOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermChecksWrite)
		if err != nil {
			return nil, err
		}
		id, err := parseUUID(in.ID, "monitoring group id")
		if err != nil {
			return nil, err
		}
		// The selector as it was: hosts that stop matching lose the
		// group's checks and need the push exactly as much as the ones
		// that start matching.
		before, err := deps.Checks.GetGroup(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		// Both selectors expanded before the write, like every other
		// check write here: the old text is gone once the update lands,
		// and the new one is already in the request body (the service
		// only trims it). An unparseable new selector simply contributes
		// no hosts — the write below is what refuses it.
		affected := affectedByGroup(ctx, deps, scope.OrgID, id, before.Selector, in.Body.Selector)
		input, err := in.Body.groupInput(true)
		if err != nil {
			return nil, err
		}
		g, err := deps.Checks.UpdateGroup(ctx, scope.OrgID, id, input)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		setAuditObject(ctx, g.ID.String(), fmt.Sprintf("updated monitoring group %q (%s, priority %d)%s", g.Name, auditSelector(g.Selector), g.Priority, placeSummary(ctx, deps, g)))
		// A new place in the tree changes the members (a within_parent
		// group follows its new parent), so the hosts after the write
		// are asked too (plan R16).
		pushAffected(ctx, deps, scope.OrgID, joinAffected(affected, affectedByGroup(ctx, deps, scope.OrgID, id)))
		return monitoringGroupAnswer(ctx, deps, g)
	}, withAudit("updateMonitoringGroup", "monitoring_group"))

	huma.Delete(hapi, "/api/v1/orgs/{org}/monitoring-groups/{id}", func(ctx context.Context, in *checkIDInput) (*okOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermChecksWrite)
		if err != nil {
			return nil, err
		}
		id, err := parseUUID(in.ID, "monitoring group id")
		if err != nil {
			return nil, err
		}
		before, err := deps.Checks.GetGroup(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		// Which hosts the deletion affects must be worked out while the
		// group and the definitions bound to it still exist: deleting the
		// group cascades those definitions away (migration 00043's ON
		// DELETE CASCADE), after which nothing names the hosts that just
		// lost them.
		affected := affectedByGroup(ctx, deps, scope.OrgID, id, before.Selector)
		children, err := childGroups(ctx, deps, scope.OrgID, id)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		if err := deps.Checks.DeleteGroup(ctx, scope.OrgID, id); err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		summary := fmt.Sprintf("deleted monitoring group %q and the checks bound to it", before.Name)
		if len(children) > 0 {
			summary += fmt.Sprintf("; its %d child groups moved up a level", len(children))
		}
		setAuditObject(ctx, id.String(), summary)
		// The database moved the children up (migration 00168); a
		// within_parent child now follows its new parent, or no parent.
		for _, c := range children {
			affected = joinAffected(affected, affectedByGroup(ctx, deps, scope.OrgID, c))
		}
		pushAffected(ctx, deps, scope.OrgID, affected)
		return &okOutput{}, nil
	}, withAudit("deleteMonitoringGroup", "monitoring_group"))

	huma.Post(hapi, "/api/v1/orgs/{org}/monitoring-groups/preview", func(ctx context.Context, in *monitoringGroupPreviewInput) (*monitoringGroupPreviewOutput, error) {
		// checks.read, not checks.write: this saves nothing, and a viewer
		// can already resolve any selector through POST /hosts/query with
		// hosts.read. Gating the editor's match count behind the write
		// permission would be a lock on a door with no room behind it.
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermChecksRead)
		if err != nil {
			return nil, err
		}
		var listed []checks.GroupHost
		hasParent := in.Body.ParentID.Sent && !in.Body.ParentID.Null && in.Body.ParentID.Value != ""
		if in.Body.GroupID != "" || hasParent {
			// An omitted parent or mode keeps the saved one, as an update
			// does (fix round 1, M-3).
			placed := checks.PlacedPreview{
				Selector: in.Body.Selector, KeepParent: !in.Body.ParentID.Sent, KeepMode: !in.Body.MembershipMode.Sent,
			}
			if in.Body.MembershipMode.Sent && !in.Body.MembershipMode.Null {
				placed.Mode = checks.MembershipMode(in.Body.MembershipMode.Value)
			}
			if in.Body.GroupID != "" {
				groupID, err := parseUUID(in.Body.GroupID, "monitoring group id")
				if err != nil {
					return nil, err
				}
				placed.GroupID = &groupID
			}
			if hasParent {
				parentID, err := parseUUID(in.Body.ParentID.Value, "parent group id")
				if err != nil {
					return nil, err
				}
				placed.ParentID = &parentID
			}
			listed, err = deps.Checks.PreviewPlaced(ctx, scope.OrgID, placed)
			if err != nil {
				return nil, mapChecksErr(ctx, err)
			}
		} else {
			ids, err := deps.Checks.Preview(ctx, scope.OrgID, in.Body.Selector)
			if err != nil {
				// An unparseable selector arrives as checks.ErrInvalidInput
				// carrying the parser's own message, which names where the
				// expression went wrong — mapChecksErr answers 400 with it,
				// the same answer and wording saving that selector would give.
				return nil, mapChecksErr(ctx, err)
			}
			for _, id := range ids {
				listed = append(listed, checks.GroupHost{HostID: id, Source: checks.SourceSelector})
			}
		}
		byID, err := hostsByID(ctx, deps, scope.OrgID)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		// The host list and the match were read separately; a host deleted
		// in between is simply no longer listed.
		names, err := groupNamesByID(ctx, deps, scope.OrgID)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		out := &monitoringGroupPreviewOutput{}
		out.Body.Hosts, out.Body.Count = toGroupHostDTOs(listed, byID, names)
		return out, nil
	}) // no withAudit: this is a read (a POST only because the selector is
	// a request body, not a query param) — see auditAllowlist's entry for
	// this exact route (audit_coverage_test.go).

	// The host page's "Monitoring groups" card (backlog 4.1a): every group
	// the host is in, ancestors included, in tree order.
	huma.Get(hapi, "/api/v1/orgs/{org}/hosts/{id}/monitoring-groups", func(ctx context.Context, in *checkIDInput) (*monitoringGroupListOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermChecksRead)
		if err != nil {
			return nil, err
		}
		hostID, err := parseUUID(in.ID, "host id")
		if err != nil {
			return nil, err
		}
		if _, err := deps.Hosts.GetHost(ctx, scope.OrgID, hostID); err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		groups, err := deps.Checks.GroupsForHost(ctx, scope.OrgID, hostID)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		view, err := loadGroupTreeView(ctx, deps, scope.OrgID)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		out := &monitoringGroupListOutput{}
		out.Body.Groups = make([]monitoringGroupDTO, len(groups))
		for i, g := range groups {
			out.Body.Groups[i] = toMonitoringGroupDTO(g, view)
		}
		slices.SortFunc(out.Body.Groups, func(a, b monitoringGroupDTO) int {
			return slices.Compare(append(slices.Clone(a.Path), a.Name), append(slices.Clone(b.Path), b.Name))
		})
		return out, nil
	})

	registerMonitoringGroupMemberRoutes(hapi, deps) // .../monitoring-groups/{id}/members... (backlog 4.1)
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

// joinAffected is both answers' hosts, each once; whole-organization wins.
func joinAffected(a, b checks.Affected) checks.Affected {
	if a.WholeOrg || b.WholeOrg {
		return checks.Affected{WholeOrg: true}
	}
	seen := map[uuid.UUID]struct{}{}
	out := checks.Affected{}
	for _, id := range append(slices.Clone(a.Hosts), b.Hosts...) {
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			out.Hosts = append(out.Hosts, id)
		}
	}
	return out
}

// childGroups lists the ids of the group's children.
func childGroups(ctx context.Context, deps Deps, orgID, id uuid.UUID) ([]uuid.UUID, error) {
	groups, err := deps.Checks.ListGroups(ctx, orgID)
	if err != nil {
		return nil, err
	}
	var out []uuid.UUID
	for _, g := range groups {
		if g.ParentID != nil && *g.ParentID == id {
			out = append(out, g.ID)
		}
	}
	return out, nil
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
