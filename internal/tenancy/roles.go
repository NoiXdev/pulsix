// Package tenancy implements organizations, memberships, roles and invitations.
package tenancy

// Role is an org membership role.
type Role string

// Roles from most to least privileged.
const (
	RoleOwner    Role = "owner"
	RoleAdmin    Role = "admin"
	RoleOperator Role = "operator"
	RoleViewer   Role = "viewer"
)

// Permission names an action checked by the API layer.
type Permission string

// Permissions used in v0.1.
const (
	PermOrgManage     Permission = "org.manage"
	PermOrgDelete     Permission = "org.delete"
	PermMembersManage Permission = "members.manage"
	PermTokensManage  Permission = "tokens.manage"
	PermHostsRead     Permission = "hosts.read"
	PermHostsWrite    Permission = "hosts.write"
	PermAuditRead     Permission = "audit.read"

	PermInventoryRead    Permission = "inventory.read"
	PermInventoryWrite   Permission = "inventory.write"
	PermCredentialsRead  Permission = "credentials.read"
	PermCredentialsWrite Permission = "credentials.write"

	PermReposRead      Permission = "repos.read"
	PermReposWrite     Permission = "repos.write"
	PermPlaybooksRead  Permission = "playbooks.read"
	PermPlaybooksWrite Permission = "playbooks.write"

	PermTemplatesRead  Permission = "templates.read"
	PermTemplatesWrite Permission = "templates.write"

	// Jobs is the run view (backlog 2.12): reading runs, their events and
	// their live stream needs no more than reading the hosts and
	// templates involved; triggering a run, cancelling one and retrying
	// its failed hosts are operator actions, the same bar
	// templates.write clears.
	PermJobsRead Permission = "jobs.read"
	PermJobsRun  Permission = "jobs.run"
	// PermJobsRequest asks for a run that a person then approves (spec
	// 2026-11-16 assistant access, "Run requests"): the operator bar
	// jobs.run clears, because an approved request starts a run.
	PermJobsRequest Permission = "jobs.request"
	// PermAutomationRequest asks for a schedule (create, change, resume)
	// that a person then approves, and pauses or deletes one directly
	// (spec 2026-11-25 assistant API gaps, C): the operator bar
	// templates.write clears.
	PermAutomationRequest Permission = "automation.request"

	PermWorkersRead  Permission = "workers.read"
	PermWorkersWrite Permission = "workers.write"

	// Agents (v0.3a, spec §8): the host agents that report monitoring
	// data, and the enrollment tokens that admit them.
	PermAgentsRead  Permission = "agents.read"
	PermAgentsWrite Permission = "agents.write"

	// PermDevicesApprove approves or rejects a device that enrolled through
	// a rollout link and waits for approval (backlog 3.137, spec
	// 2026-11-28 agent rollout link, goal 7). It is the first permission a
	// member can hold as an extra on top of their role (extras.go).
	PermDevicesApprove Permission = "devices.approve"

	// Monitoring checks (v0.3b-1, spec docs/superpowers/specs/2026-09-27-
	// v0.3b-checks-design.md, "API and permissions"): the check
	// definitions, the monitoring groups that bind them to sets of hosts,
	// and the per-host effective set, current values and graphs.
	PermChecksRead  Permission = "checks.read"
	PermChecksWrite Permission = "checks.write"

	// PermAlertsHandle covers acknowledging and snoozing an alert (and
	// undoing either) without editing the checks behind it, so an
	// assistant token can triage alerts without checks.write.
	PermAlertsHandle Permission = "alerts.handle"

	PermChannelsRead  Permission = "channels.read"
	PermChannelsWrite Permission = "channels.write"

	PermMaintenanceRead  Permission = "maintenance.read"
	PermMaintenanceWrite Permission = "maintenance.write"

	// Status pages (spec docs/superpowers/specs/2026-12-01-status-pages-
	// design.md): the organization's public pages, their sections and
	// components.
	PermStatusPagesRead  Permission = "statuspages.read"
	PermStatusPagesWrite Permission = "statuspages.write"

	// Org settings (backlog 2.44): everyone in the organization may read
	// its job settings; only an admin changes them, the same bar
	// org.manage clears.
	PermOrgSettingsRead  Permission = "org.settings.read"
	PermOrgSettingsWrite Permission = "org.settings.write"
)

// rank orders roles from least to most privileged. A role absent from this
// map (an unknown or invalid Role value) has rank 0, lower than every known
// role — see Allows and Lower for why that matters.
var rank = map[Role]int{RoleViewer: 1, RoleOperator: 2, RoleAdmin: 3, RoleOwner: 4}

// matrix is the fixed, minimum-role-per-permission table: owner can do
// everything, admin everything except deleting the org, operator can read
// and write hosts, read and write inventory, read the audit log, read
// credentials, manage git repositories, playbooks and job templates,
// viewer can only read. Writing a credential (creating, rotating or
// deleting one) needs admin.
var matrix = map[Permission]Role{
	PermOrgManage:        RoleAdmin,
	PermOrgDelete:        RoleOwner,
	PermMembersManage:    RoleAdmin,
	PermTokensManage:     RoleAdmin,
	PermHostsRead:        RoleViewer,
	PermHostsWrite:       RoleOperator,
	PermAuditRead:        RoleOperator,
	PermInventoryRead:    RoleViewer,
	PermInventoryWrite:   RoleOperator,
	PermCredentialsRead:  RoleOperator,
	PermCredentialsWrite: RoleAdmin,
	PermReposRead:        RoleViewer,
	PermReposWrite:       RoleOperator,
	PermPlaybooksRead:    RoleViewer,
	PermPlaybooksWrite:   RoleOperator,
	// Job templates sit between playbooks and jobs: reading one needs no
	// more than a playbook run configuration reveals (the plan does not
	// name a template permission — templates.read/write fill that gap,
	// following the repos/playbooks shape).
	PermTemplatesRead:  RoleViewer,
	PermTemplatesWrite: RoleOperator,
	// Runs are read-only for a viewer and operator-drivable, mirroring
	// templates: the run view shows what a run did, and operators trigger,
	// cancel and retry runs.
	PermJobsRead: RoleViewer,
	PermJobsRun:  RoleOperator,
	// Requesting a run is no less than starting one once approved.
	PermJobsRequest: RoleOperator,
	// Asking for a schedule is no less than creating one once approved.
	PermAutomationRequest: RoleOperator,
	// Workers are infrastructure: owner and admin see and manage them
	// (spec 2026-09-18 §4).
	PermWorkersRead:  RoleAdmin,
	PermWorkersWrite: RoleAdmin,
	// Agents (v0.3a) follow hosts, not workers: an agent belongs to one
	// host and is part of operating it, so a viewer sees which hosts
	// report and an operator enrolls and revokes them. Workers sit a
	// level higher (they execute for the whole organization) and stay
	// admin-only.
	PermAgentsRead:  RoleViewer,
	PermAgentsWrite: RoleOperator,
	// Approving a waiting device admits it as a host, so it sits at
	// hosts.write's bar: whoever may change hosts by role may approve
	// one, and a member below that bar needs the extra permission.
	PermDevicesApprove: RoleOperator,
	// Checks (v0.3b-1) mirror agents for the same reason: what is
	// measured on a host, and the graphs that come out of it, are part of
	// operating that host — a viewer reads them, an operator changes
	// them. Nothing here reveals a credential or reaches outside the
	// organization, so no higher bar than hosts.write applies.
	PermChecksRead:  RoleViewer,
	PermChecksWrite: RoleOperator,
	// Acknowledging or snoozing an alert is operating work, as checks.write.
	PermAlertsHandle: RoleOperator,
	// Notification channels (spec 2026-09-18 §5): operators see them —
	// they pick channels for a schedule's rules and read the delivery log —
	// and admins manage them, because a channel decides where the
	// organization's information leaves Pulsix.
	PermChannelsRead:  RoleOperator,
	PermChannelsWrite: RoleAdmin,
	// Maintenance windows (§6) are part of operating hosts: everyone sees
	// them, operators plan them.
	PermMaintenanceRead:  RoleViewer,
	PermMaintenanceWrite: RoleOperator,
	// Status pages: every member sees what the organization publishes,
	// operators edit it, the same bar as checks.write.
	PermStatusPagesRead:  RoleViewer,
	PermStatusPagesWrite: RoleOperator,
	// Org settings (backlog 2.44): a viewer reads the job settings (a
	// refusal message names the requirement, so it must be visible); an
	// admin changes them, since the toggle decides what jobs may run
	// against at all.
	PermOrgSettingsRead:  RoleViewer,
	PermOrgSettingsWrite: RoleAdmin,
}

// Allows reports whether role may perform perm. It is total: an unknown role
// or an unknown permission answers false rather than panicking, so a typo'd
// permission constant fails closed instead of granting access to everyone
// (a zero-value lookup in rank would otherwise compare 0 >= 0 and succeed).
func Allows(role Role, perm Permission) bool {
	r, roleKnown := rank[role]
	min, permKnown := matrix[perm]
	return roleKnown && permKnown && r >= rank[min]
}

// Lower returns the less privileged of two roles. An unknown role ranks
// lowest, so Lower is always safe to call with attacker- or
// caller-controlled input on either side.
func Lower(a, b Role) Role {
	if rank[a] <= rank[b] {
		return a
	}
	return b
}

// Valid reports whether r is a known role.
func Valid(r Role) bool { _, ok := rank[r]; return ok }

// Highest returns the most privileged of roles: what a personal token's
// assistant areas are validated against, its highest grant cap (backlog
// 3.100). An unknown role ranks lowest, as in Lower, so it only wins when
// nothing known is given; no roles at all is the empty role.
func Highest(roles ...Role) Role {
	var best Role
	for i, r := range roles {
		if i == 0 || rank[r] > rank[best] {
			best = r
		}
	}
	return best
}
