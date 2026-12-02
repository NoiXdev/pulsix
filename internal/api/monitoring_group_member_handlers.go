package api

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// A monitoring group's manual entries (backlog 4.1): a group's hosts are
// the hosts its selector matches, plus the hosts added to it, minus the
// hosts excluded from it. Same permissions as editing the group: a viewer
// reads, an operator writes.

// groupHostDTO is a host listed with a group, and why.
type groupHostDTO struct {
	ID        string       `json:"id"`
	Name      string       `json:"name"`
	Monitored bool         `json:"monitored"`
	Source    string       `json:"source" enum:"selector,added,excluded,child,filtered" doc:"selector: the selector matches it; added: added by hand; excluded: excluded by hand, so not a member; child: a member through a child group (via); filtered: added by hand, but the parent group does not have it or an ancestor excludes it, so not a member"`
	Via       *groupRefDTO `json:"via,omitempty" doc:"The child group a host of source child comes through"`
}

// groupRefDTO names a monitoring group.
type groupRefDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type groupMembersOutput struct {
	Body struct {
		Count int            `json:"count" doc:"The group's members: every listed host that is not excluded or filtered, its child groups' members included"`
		Hosts []groupHostDTO `json:"hosts"`
	}
}

type groupMemberPathInput struct {
	Org    string `path:"org"`
	ID     string `path:"id"`
	HostID string `path:"host_id"`
}

type groupMemberSetInput struct {
	Org    string `path:"org"`
	ID     string `path:"id"`
	HostID string `path:"host_id"`
	Body   struct {
		Mode string `json:"mode" enum:"added,excluded" doc:"added: a member whatever the selector says; excluded: never a member"`
	}
}

type groupMemberDTO struct {
	GroupID   string    `json:"group_id"`
	HostID    string    `json:"host_id"`
	Mode      string    `json:"mode" enum:"added,excluded"`
	UpdatedAt time.Time `json:"updated_at" doc:"When the host got its current mode"`
}

type groupMemberOutput struct {
	Body struct {
		Member groupMemberDTO `json:"member"`
	}
}

// toGroupHostDTOs names the listed hosts, sorted by name, and counts the
// members. A host deleted between the two reads is left out.
func toGroupHostDTOs(listed []checks.GroupHost, byID map[uuid.UUID]hostSummary, groupNames map[uuid.UUID]string) ([]groupHostDTO, int) {
	out := make([]groupHostDTO, 0, len(listed))
	count := 0
	for _, h := range listed {
		s, ok := byID[h.HostID]
		if !ok {
			continue
		}
		dto := groupHostDTO{ID: h.HostID.String(), Name: s.Name, Monitored: s.Monitored, Source: string(h.Source)}
		if h.Via != uuid.Nil {
			dto.Via = &groupRefDTO{ID: h.Via.String(), Name: groupNames[h.Via]}
		}
		out = append(out, dto)
		if h.Source != checks.SourceExcluded && h.Source != checks.SourceFiltered {
			count++
		}
	}
	slices.SortFunc(out, func(a, b groupHostDTO) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out, count
}

// registerMonitoringGroupMemberRoutes wires the members list and the
// per-host entries.
func registerMonitoringGroupMemberRoutes(hapi huma.API, deps Deps) {
	huma.Get(hapi, "/api/v1/orgs/{org}/monitoring-groups/{id}/members", func(ctx context.Context, in *checkIDInput) (*groupMembersOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermChecksRead)
		if err != nil {
			return nil, err
		}
		id, err := parseUUID(in.ID, "monitoring group id")
		if err != nil {
			return nil, err
		}
		listed, err := deps.Checks.GroupHosts(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		byID, err := hostsByID(ctx, deps, scope.OrgID)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		names, err := groupNamesByID(ctx, deps, scope.OrgID)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		out := &groupMembersOutput{}
		out.Body.Hosts, out.Body.Count = toGroupHostDTOs(listed, byID, names)
		return out, nil
	})

	huma.Put(hapi, "/api/v1/orgs/{org}/monitoring-groups/{id}/members/{host_id}", func(ctx context.Context, in *groupMemberSetInput) (*groupMemberOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermChecksWrite)
		if err != nil {
			return nil, err
		}
		group, hostName, hostID, err := groupMemberTarget(ctx, deps, scope.OrgID, in.ID, in.HostID)
		if err != nil {
			return nil, err
		}
		affected := affectedByGroupHost(ctx, deps, scope.OrgID, group.ID, hostID)
		m, changed, err := deps.Checks.SetGroupMember(ctx, scope.OrgID, group.ID, hostID, checks.MemberMode(in.Body.Mode))
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		out := &groupMemberOutput{}
		out.Body.Member = groupMemberDTO{GroupID: m.GroupID.String(), HostID: m.HostID.String(), Mode: string(m.Mode), UpdatedAt: m.UpdatedAt}
		if !changed {
			// The host already had this mode: nothing changed, so there is
			// nothing to record and nothing to push.
			skipAudit(ctx)
			return out, nil
		}
		summary := fmt.Sprintf("added host %q to monitoring group %q", hostName, group.Name)
		if m.Mode == checks.MemberExcluded {
			summary = fmt.Sprintf("excluded host %q from monitoring group %q", hostName, group.Name)
		}
		setAuditObject(ctx, group.ID.String(), summary)
		pushAffected(ctx, deps, scope.OrgID, affected)
		return out, nil
	}, withAudit("setMonitoringGroupMember", "monitoring_group"))

	huma.Delete(hapi, "/api/v1/orgs/{org}/monitoring-groups/{id}/members/{host_id}", func(ctx context.Context, in *groupMemberPathInput) (*okOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermChecksWrite)
		if err != nil {
			return nil, err
		}
		group, hostName, hostID, err := groupMemberTarget(ctx, deps, scope.OrgID, in.ID, in.HostID)
		if err != nil {
			return nil, err
		}
		affected := affectedByGroupHost(ctx, deps, scope.OrgID, group.ID, hostID)
		if err := deps.Checks.RemoveGroupMember(ctx, scope.OrgID, group.ID, hostID); err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		setAuditObject(ctx, group.ID.String(), fmt.Sprintf("removed the manual entry for host %q in monitoring group %q", hostName, group.Name))
		pushAffected(ctx, deps, scope.OrgID, affected)
		return &okOutput{}, nil
	}, withAudit("removeMonitoringGroupMember", "monitoring_group"))
}

// groupMemberTarget resolves an entry's path: the organization's group and
// host (404 for either when it is not the organization's), and the host's
// name for the audit summary.
func groupMemberTarget(ctx context.Context, deps Deps, orgID uuid.UUID, rawGroup, rawHost string) (checks.Group, string, uuid.UUID, error) {
	groupID, err := parseUUID(rawGroup, "monitoring group id")
	if err != nil {
		return checks.Group{}, "", uuid.Nil, err
	}
	hostID, err := parseUUID(rawHost, "host id")
	if err != nil {
		return checks.Group{}, "", uuid.Nil, err
	}
	group, err := deps.Checks.GetGroup(ctx, orgID, groupID)
	if err != nil {
		return checks.Group{}, "", uuid.Nil, mapChecksErr(ctx, err)
	}
	host, err := deps.Hosts.GetHost(ctx, orgID, hostID)
	if err != nil {
		return checks.Group{}, "", uuid.Nil, mapChecksErr(ctx, err)
	}
	return group, host.Name, hostID, nil
}

// affectedByGroupHost is affectedByGroup for one host's entry.
func affectedByGroupHost(ctx context.Context, deps Deps, orgID, groupID, hostID uuid.UUID) checks.Affected {
	affected, err := deps.Checks.AffectedHostsForGroupHost(ctx, orgID, groupID, hostID)
	if err != nil {
		logAffectedFailure(ctx, "check configuration push: resolve the host of a group entry", err,
			"org_id", orgID, "group_id", groupID, "host_id", hostID)
		return checks.Affected{}
	}
	return affected
}
