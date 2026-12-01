import type { Role } from '../../lib/roles.ts';

/**
 * The areas an assistant token can hold (internal/tenancy/areas.go): named
 * sets of permissions the owner picks when creating the token. A write
 * area includes its read area, so ticking one ticks the other.
 */
export type Area =
  | 'inventory.read'
  | 'inventory.write'
  | 'repos.read'
  | 'repos.write'
  | 'templates.read'
  | 'templates.write'
  | 'credentials.names'
  | 'jobs.read'
  | 'jobs.request'
  | 'monitoring.read'
  | 'alerts.handle'
  | 'activity.read'
  | 'automation.request'
  | 'monitoring.write'
  | 'devices.approve';

/** One row of the area grid: a read area and the area that writes it. */
export interface AreaRow {
  key: 'inventory' | 'repos' | 'templates' | 'jobs' | 'monitoring';
  read: Area;
  write: Area;
}

export const AREA_ROWS: readonly AreaRow[] = [
  { key: 'inventory', read: 'inventory.read', write: 'inventory.write' },
  { key: 'repos', read: 'repos.read', write: 'repos.write' },
  { key: 'templates', read: 'templates.read', write: 'templates.write' },
  { key: 'jobs', read: 'jobs.read', write: 'jobs.request' },
  { key: 'monitoring', read: 'monitoring.read', write: 'alerts.handle' },
];

export const CREDENTIALS_AREA: Area = 'credentials.names';
export const ACTIVITY_AREA: Area = 'activity.read';
/** Asking for schedules a person approves, and pausing or deleting them
 * (spec 2026-11-25 C): on its own, like the activity log. */
export const AUTOMATION_AREA: Area = 'automation.request';

/** Adding hosts to monitoring groups by hand, excluding them or removing
 * the entry (backlog 2.152): on its own line, it includes monitoring.read. */
export const MONITORING_WRITE_AREA: Area = 'monitoring.write';
/** Approving or rejecting devices waiting after a rollout link (backlog
 * 2.152): a member's decision, so only a personal token holds it. */
export const DEVICES_AREA: Area = 'devices.approve';

/** The areas only a personal token can hold (tenancy.PersonalOnlyArea). */
export const PERSONAL_ONLY_AREAS: readonly Area[] = [DEVICES_AREA];

/** Every area in the order the grid shows them. */
const ORDER: readonly Area[] = [
  ...AREA_ROWS.flatMap((r) => [r.read, r.write]),
  MONITORING_WRITE_AREA,
  CREDENTIALS_AREA,
  ACTIVITY_AREA,
  AUTOMATION_AREA,
  DEVICES_AREA,
];

/** The read area each write area includes: the grid's rows, plus the
 * write areas on a line of their own. */
const INCLUDES: ReadonlyArray<readonly [Area, Area]> = [
  ...AREA_ROWS.map((r) => [r.write, r.read] as const),
  [MONITORING_WRITE_AREA, 'monitoring.read'],
];

/** The extra permission (members' extras, backlog 3.137a) that lets a
 * personal token of a member whose role is too low hold the area. */
const EXTRA_FOR: Partial<Record<Area, string>> = { 'devices.approve': 'devices.approve' };

/** Every extra permission an area stands for. */
export const AREA_EXTRAS: readonly string[] = Object.values(EXTRA_FOR) as string[];

/** The lowest role whose permissions cover the area: the server refuses
 * (422) an area the token's role cannot cover. */
const MINIMUM_ROLE: Record<Area, Role> = {
  'inventory.read': 'viewer',
  'repos.read': 'viewer',
  'templates.read': 'viewer',
  'jobs.read': 'viewer',
  'monitoring.read': 'viewer',
  'alerts.handle': 'operator',
  'activity.read': 'operator',
  'inventory.write': 'operator',
  'repos.write': 'operator',
  'templates.write': 'operator',
  'credentials.names': 'operator',
  'jobs.request': 'operator',
  'automation.request': 'operator',
  'monitoring.write': 'operator',
  'devices.approve': 'operator',
};

const RANK: Record<Role, number> = { viewer: 1, operator: 2, admin: 3, owner: 4 };

/** areaAllowed reports whether a token of `role` can hold `area`; an
 * unknown role fails closed. `extras` are the member's extra permissions a
 * personal token carries (its grant keeps the member's role): an area such
 * an extra stands for is allowed below its minimum role. */
export function areaAllowed(role: string, area: Area, extras: readonly string[] = []): boolean {
  const r = RANK[role as Role];
  if (r !== undefined && r >= RANK[MINIMUM_ROLE[area]]) return true;
  const extra = EXTRA_FOR[area];
  return extra !== undefined && extras.includes(extra);
}

/** allowedAreas drops the areas `role` (with `extras`) cannot hold,
 * keeping the order. */
export function allowedAreas(areas: readonly Area[], role: string, extras: readonly string[] = []): Area[] {
  return areas.filter((a) => areaAllowed(role, a, extras));
}

/** toggleArea ticks or unticks one area: ticking a write area ticks its
 * read area, unticking a read area unticks every write area that includes
 * it. The result is in grid order. */
export function toggleArea(areas: readonly Area[], area: Area, on: boolean): Area[] {
  const next = new Set(areas);
  if (on) {
    next.add(area);
    for (const [write, read] of INCLUDES) if (write === area) next.add(read);
  } else {
    next.delete(area);
    for (const [write, read] of INCLUDES) if (read === area) next.delete(write);
  }
  return ORDER.filter((a) => next.has(a));
}

/** displayedAreas is what a token list shows: a read area is left out when
 * a write area that includes it is there. */
export function displayedAreas(areas: readonly string[]): string[] {
  const held = new Set(areas);
  return areas.filter((a) => !INCLUDES.some(([write, read]) => read === a && held.has(write)));
}

/** sameAreas reports whether two area lists hold the same areas, in any order. */
export function sameAreas(a: readonly string[], b: readonly string[]): boolean {
  return a.length === b.length && new Set(a).size === new Set([...a, ...b]).size;
}
