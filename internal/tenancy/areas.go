package tenancy

import "slices"

// Area is a named set of permissions an assistant token may be granted
// (spec docs/superpowers/specs/2026-11-16-assistant-access-design.md,
// "Assistant tokens"). A token stores the areas its owner chose rather than
// the permissions they expand to, so the mapping lives here, in one place,
// and a token never silently gains a permission that was added to the
// matrix later.
type Area string

// The areas. A write area includes its read area.
const (
	AreaInventoryRead    Area = "inventory.read"
	AreaInventoryWrite   Area = "inventory.write"
	AreaReposRead        Area = "repos.read"
	AreaReposWrite       Area = "repos.write"
	AreaTemplatesRead    Area = "templates.read"
	AreaTemplatesWrite   Area = "templates.write"
	AreaCredentialsNames Area = "credentials.names"
	AreaJobsRead         Area = "jobs.read"
	AreaJobsRequest      Area = "jobs.request"
	AreaMonitoringRead   Area = "monitoring.read"
	AreaAlertsHandle     Area = "alerts.handle"
	AreaActivityRead     Area = "activity.read"
	// AreaAutomationRequest asks for schedules (and, later, webhook
	// triggers) that a person then approves (spec 2026-11-25 assistant API
	// gaps, C), and pauses or deletes them directly: stopping runs needs
	// no approval (decision D1).
	AreaAutomationRequest Area = "automation.request"
	// AreaMonitoringWrite changes monitoring configuration (backlog
	// 2.152): today the hosts a monitoring group adds or excludes by hand.
	// It includes monitoring.read.
	AreaMonitoringWrite Area = "monitoring.write"
	// AreaDevicesApprove approves or rejects devices waiting after a
	// rollout link (backlog 2.152). Approving is a member's decision, so
	// only a personal token holds it (PersonalOnlyArea), and its member
	// needs devices.approve by role or as an extra.
	AreaDevicesApprove Area = "devices.approve"
)

// areaOrder is the canonical order Areas returns.
var areaOrder = []Area{
	AreaInventoryRead, AreaInventoryWrite,
	AreaReposRead, AreaReposWrite,
	AreaTemplatesRead, AreaTemplatesWrite,
	AreaCredentialsNames,
	AreaJobsRead, AreaJobsRequest,
	AreaMonitoringRead, AreaAlertsHandle, AreaActivityRead,
	AreaAutomationRequest,
	AreaMonitoringWrite, AreaDevicesApprove,
}

// areaPerms maps each area to its permissions. jobs.run is deliberately in
// no area: an assistant token can request a run, never start one.
var areaPerms = map[Area][]Permission{
	AreaInventoryRead:    {PermHostsRead, PermInventoryRead},
	AreaInventoryWrite:   {PermHostsRead, PermInventoryRead, PermHostsWrite, PermInventoryWrite},
	AreaReposRead:        {PermReposRead, PermPlaybooksRead},
	AreaReposWrite:       {PermReposRead, PermPlaybooksRead, PermReposWrite, PermPlaybooksWrite},
	AreaTemplatesRead:    {PermTemplatesRead},
	AreaTemplatesWrite:   {PermTemplatesRead, PermTemplatesWrite},
	AreaCredentialsNames: {PermCredentialsRead},
	AreaJobsRead:         {PermJobsRead},
	AreaJobsRequest:      {PermJobsRead, PermJobsRequest},
	AreaMonitoringRead:   {PermAgentsRead, PermChecksRead, PermMaintenanceRead},
	AreaAlertsHandle:     {PermAgentsRead, PermChecksRead, PermMaintenanceRead, PermAlertsHandle},
	AreaActivityRead:     {PermAuditRead},
	// automation.request reads requests (and the runs an approved schedule
	// starts) like jobs.request does; it grants no write on templates or
	// repositories, and approving stays a person's.
	AreaAutomationRequest: {PermJobsRead, PermAutomationRequest},
	AreaMonitoringWrite:   {PermAgentsRead, PermChecksRead, PermMaintenanceRead, PermChecksWrite},
	AreaDevicesApprove:    {PermDevicesApprove},
}

// personalOnly lists the areas an organization token never holds: they act
// as a member, which only a personal token has.
var personalOnly = []Area{AreaDevicesApprove}

// PersonalOnlyArea reports whether only a personal token may hold a.
func PersonalOnlyArea(a Area) bool { return slices.Contains(personalOnly, a) }

// Areas returns every known area in canonical order.
func Areas() []Area { return slices.Clone(areaOrder) }

// ValidArea reports whether a is a known area.
func ValidArea(a Area) bool { _, ok := areaPerms[a]; return ok }

// AreaPermissions returns a copy of the permissions area a grants.
func AreaPermissions(a Area) ([]Permission, bool) {
	p, ok := areaPerms[a]
	return slices.Clone(p), ok
}

// AreasAllow reports whether any of areas grants perm. Unknown areas grant
// nothing, so a stored value this release does not know fails closed.
func AreasAllow(areas []Area, perm Permission) bool {
	for _, a := range areas {
		if slices.Contains(areaPerms[a], perm) {
			return true
		}
	}
	return false
}

// RoleAllowsArea reports whether role holds every permission of area, so
// an area granted to a token capped at role is not dead weight.
func RoleAllowsArea(role Role, a Area) bool {
	perms, ok := areaPerms[a]
	if !ok {
		return false
	}
	for _, p := range perms {
		if !Allows(role, p) {
			return false
		}
	}
	return true
}

// RoleWithExtrasAllowsArea is RoleAllowsArea for a member who also holds
// extras: each permission of area is held by role or is a grantable extra
// in extras. A permission off the allow-list counts for nothing.
func RoleWithExtrasAllowsArea(role Role, extras []Permission, a Area) bool {
	perms, ok := areaPerms[a]
	if !ok {
		return false
	}
	for _, p := range perms {
		if !Allows(role, p) && (!Grantable(p) || !slices.Contains(extras, p)) {
			return false
		}
	}
	return true
}

// MinimumRole returns the lowest role that holds every permission of a
// (backlog 2.153: the tool catalogue shows it per tool). A member below it
// may still reach the area through an extra permission
// (RoleWithExtrasAllowsArea). It is false for an unknown area, or one no
// role covers.
func MinimumRole(a Area) (Role, bool) {
	for _, r := range []Role{RoleViewer, RoleOperator, RoleAdmin, RoleOwner} {
		if RoleAllowsArea(r, a) {
			return r, true
		}
	}
	return "", false
}
