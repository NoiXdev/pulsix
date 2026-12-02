package api

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/danielgtaylor/huma/v2"

	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// The Monitoring groups page (v0.3b-1, spec "API and permissions"): a
// named, saved host-tag selector with a priority, used to bind check
// definitions to a set of hosts at once. Same permissions as the
// definitions themselves (check_handlers.go): a viewer reads, an operator
// writes.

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
		pushAffected(ctx, deps, scope.OrgID, affected.Join(affectedByGroup(ctx, deps, scope.OrgID, id)))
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
		children, err := deps.Checks.ChildGroups(ctx, scope.OrgID, id)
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
			affected = affected.Join(affectedByGroup(ctx, deps, scope.OrgID, c))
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
