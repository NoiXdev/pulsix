package mcp

import (
	"context"
	"net/http"

	"github.com/noixdev/pulsix/internal/tenancy"
)

// The monitoring group entry tools (backlog 2.152): a monitoring group's
// hosts are the hosts its selector matches, plus hosts added by hand,
// minus hosts excluded by hand (backlog 4.1). These write the hand-made
// entries through PUT and DELETE /monitoring-groups/{id}/members/{host_id},
// the routes the GUI uses, so checks.write, the audit and the agent push
// are theirs. All of them need monitoring.write.

type monitoringGroupHostArgs struct {
	MonitoringGroupID string `json:"monitoring_group_id" jsonschema:"the monitoring group's id (list_monitoring_groups)"`
	HostID            string `json:"host_id" jsonschema:"the host's id (list_hosts or list_agents)"`
}

// groupEntryEffects tells the assistant what an entry changes and what it
// does not.
const groupEntryEffects = "Being a member decides which of the group's checks run on the host and which of its alert rules, alert routes and maintenance windows apply to it; when a check is bound to the group, the host's agent gets its changed checks at once. It pauses no schedule or trigger and sends no notification itself."

func monitoringGroupTools() []toolDef {
	const area = tenancy.AreaMonitoringWrite
	setMode := func(mode string) func(ctx context.Context, c *caller, in monitoringGroupHostArgs) (any, error) {
		return func(ctx context.Context, c *caller, in monitoringGroupHostArgs) (any, error) {
			return send(ctx, c, http.MethodPut, map[string]any{"mode": mode}, "", "/monitoring-groups/%s/members/%s", in.MonitoringGroupID, in.HostID)
		}
	}
	return []toolDef{
		define("add_monitoring_group_host", "Add host to monitoring group", "Add a host to a monitoring group by hand: it is a member whatever the group's selector says, and an exclusion of it there is replaced. Adding a host that is already added changes nothing. In a child group whose membership_mode is within_parent the host counts only when it is directly in the parent group, and a host the parent group excludes never counts; such an entry is listed with source filtered. "+groupEntryEffects,
			area, writeTool, setMode("added")),
		define("exclude_monitoring_group_host", "Exclude host from monitoring group", "Exclude a host from a monitoring group by hand: it is never a member, even when the group's selector matches it, and an addition of it there is replaced. The exclusion covers the group's whole branch: the host is not a member of any of its child groups either. Excluding a host that is already excluded changes nothing. "+groupEntryEffects,
			area, writeTool, setMode("excluded")),
		define("remove_monitoring_group_entry", "Remove monitoring group entry", "Remove a host's hand-made entry (added or excluded) from a monitoring group, so the group's selector alone decides again whether it is a member; list_monitoring_group_members shows the entries as source added, excluded or filtered (added, but kept out by the parent group). A host without an entry is refused as not found. "+groupEntryEffects,
			area, writeTool, func(ctx context.Context, c *caller, in monitoringGroupHostArgs) (any, error) {
				return send(ctx, c, http.MethodDelete, nil, "", "/monitoring-groups/%s/members/%s", in.MonitoringGroupID, in.HostID)
			}),
	}
}
