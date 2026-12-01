/**
 * The SPA-side mirror of the server's permission table
 * (internal/tenancy/roles.go): the session carries no permission list, but
 * every org response carries the caller's role, and the role→permission
 * matrix is a fixed, published shape — mirroring the minimum-role table
 * here keeps write affordances off the page for the roles the server would
 * refuse anyway, without inventing a second source of truth for the
 * *server's* answers (a 403 is still the gate; this only decides what the
 * UI offers).
 */
export type Role = 'owner' | 'admin' | 'operator' | 'viewer';

export type UiPermission =
  | 'hosts.read'
  | 'hosts.write'
  | 'inventory.write'
  | 'credentials.read'
  | 'credentials.write'
  | 'repos.write'
  | 'playbooks.write'
  | 'templates.write'
  | 'jobs.run'
  | 'workers.read'
  | 'workers.write'
  | 'agents.read'
  | 'agents.write'
  | 'devices.approve'
  | 'checks.read'
  | 'checks.write'
  | 'channels.read'
  | 'channels.write'
  | 'maintenance.write'
  | 'statuspages.read'
  | 'statuspages.write'
  | 'alerts.handle'
  | 'org.manage'
  | 'org.settings.read'
  | 'org.settings.write'
  | 'members.manage'
  | 'tokens.manage';

/** Minimum role per permission, exactly internal/tenancy/roles.go's matrix:
 * operators drive hosts, inventory, repos, playbooks, templates and runs
 * (and may read credentials); credentials are an admin write. Channels
 * (spec §5): operators read them and their delivery log, admins manage
 * them. */
const MINIMUM_ROLE: Record<UiPermission, Role> = {
  // Every member reads the hosts (and so the clusters their nodes form,
  // backlog 3.133).
  'hosts.read': 'viewer',
  'hosts.write': 'operator',
  'inventory.write': 'operator',
  'credentials.read': 'operator',
  'credentials.write': 'admin',
  'repos.write': 'operator',
  'playbooks.write': 'operator',
  'templates.write': 'operator',
  'jobs.run': 'operator',
  'workers.read': 'admin',
  'workers.write': 'admin',
  // Agents (v0.3a) follow hosts, not workers: an agent belongs to one
  // host, so a viewer sees which hosts report and an operator enrols and
  // revokes them.
  'agents.read': 'viewer',
  'agents.write': 'operator',
  // Approving devices that wait after a rollout link (backlog 3.137) sits
  // at hosts.write's bar. A member below it can hold it as an extra
  // permission, which this role-only mirror does not see.
  'devices.approve': 'operator',
  // Monitoring checks (v0.3b-1) mirror agents: what is measured on a host
  // is part of operating it, so a viewer reads the definitions, groups and
  // graphs and an operator edits them.
  'checks.read': 'viewer',
  'checks.write': 'operator',
  'channels.read': 'operator',
  'channels.write': 'admin',
  'maintenance.write': 'operator',
  // Status pages (spec 2026-12-01): every member sees what the
  // organization publishes, operators edit it (the bar of checks.write).
  'statuspages.read': 'viewer',
  'statuspages.write': 'operator',
  // Acknowledging and snoozing alerts (PermAlertsHandle): an operator
  // handles what monitoring raises without editing the checks.
  'alerts.handle': 'operator',
  // Renaming the organization (internal/tenancy/roles.go PermOrgManage).
  'org.manage': 'admin',
  // The organization's settings (PermOrgSettingsRead/Write): every member
  // reads them, admins change them — today the monitoring setting
  // (backlog 3.57).
  'org.settings.read': 'viewer',
  'org.settings.write': 'admin',
  // Changing a member's role or removing a member (PermMembersManage). The
  // owner rules on top (only an owner touches an owner, the last owner
  // stays) are the server's.
  'members.manage': 'admin',
  // Creating and revoking the organization's API and assistant tokens
  // (PermTokensManage); the Developer area links there for these roles only.
  'tokens.manage': 'admin',
};

const RANK: Record<Role, number> = { viewer: 1, operator: 2, admin: 3, owner: 4 };

/** may reports whether role may perform perm. An unknown role or
 * permission fails closed, the same fail-closed rule the server applies. */
export function may(role: string | undefined | null, perm: UiPermission): boolean {
  const r = RANK[role as Role];
  const min = MINIMUM_ROLE[perm];
  return r !== undefined && min !== undefined && r >= RANK[min];
}

/** mayWith is may, also honouring the extra permissions the caller holds
 * beyond the role (backlog 3.137b: GET /orgs/{org} lists them as this
 * credential carries them). */
export function mayWith(role: string | undefined | null, extras: readonly string[] | undefined | null, perm: UiPermission): boolean {
  return may(role, perm) || (extras ?? []).includes(perm);
}
