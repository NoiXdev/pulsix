import type { MonitoringGroup } from '../../api/types.ts';

/** How deep monitoring groups nest (backlog 4.1a); the server refuses more. */
export const MAX_GROUP_DEPTH = 5;

/** A group's full path, root first and ending with the group itself. */
export function fullPath(g: Pick<MonitoringGroup, 'name' | 'path'>): string[] {
  return [...(g.path ?? []), g.name];
}

/** A group's path as one label, "Linux servers / Build machines". */
export function pathLabel(g: Pick<MonitoringGroup, 'name' | 'path'>): string {
  return fullPath(g).join(' / ');
}

const collator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });

/**
 * comparePaths orders groups into tree order: a parent right before its
 * children, siblings by name. It compares the paths name by name with the
 * collator; on an equal prefix the shorter path, the ancestor, comes first.
 * A joined key cannot do this: the collation ignores a separator like NUL,
 * so "web / prod" would land after "webapp" (fix round 1, I-2).
 */
export function comparePaths(a: Pick<MonitoringGroup, 'name' | 'path'>, b: Pick<MonitoringGroup, 'name' | 'path'>): number {
  const pa = fullPath(a);
  const pb = fullPath(b);
  for (let i = 0; i < Math.min(pa.length, pb.length); i++) {
    const c = collator.compare(pa[i], pb[i]);
    if (c !== 0) return c;
    // Names the collator calls equal ("Web" and "web", "cafe" and "café")
    // are still different groups: order them strictly, so each keeps its
    // children right under it (re-review N-1).
    if (pa[i] !== pb[i]) return pa[i] < pb[i] ? -1 : 1;
  }
  return pa.length - pb.length;
}

/** treeRanks numbers groups in tree order, for a list column to sort by. */
export function treeRanks(groups: readonly MonitoringGroup[]): Map<string, number> {
  return new Map([...groups].sort(comparePaths).map((g, i) => [g.id, i]));
}

/** The ids of the groups that have at least one child. */
export function parentsOf(groups: readonly MonitoringGroup[]): Set<string> {
  return new Set(groups.flatMap((g) => (g.parent_id ? [g.parent_id] : [])));
}

/** Every id below `id`: its children, their children, and so on. */
export function descendantsOf(groups: readonly MonitoringGroup[], id: string): Set<string> {
  const out = new Set<string>();
  let frontier = [id];
  while (frontier.length > 0) {
    const next: string[] = [];
    for (const g of groups) {
      if (g.parent_id && frontier.includes(g.parent_id) && !out.has(g.id)) {
        out.add(g.id);
        next.push(g.id);
      }
    }
    frontier = next;
  }
  return out;
}

/**
 * visibleRows drops the groups under a collapsed ancestor, keeping the
 * order given.
 */
export function visibleRows(groups: readonly MonitoringGroup[], collapsed: ReadonlySet<string>): MonitoringGroup[] {
  if (collapsed.size === 0) return [...groups];
  const hidden = new Set<string>();
  for (const id of collapsed) for (const d of descendantsOf(groups, id)) hidden.add(d);
  return groups.filter((g) => !hidden.has(g.id));
}

/**
 * validParents is every group `self` (undefined for a new group) may be
 * placed under: not itself, not one of its descendants, and not so deep
 * that it or its subtree would pass five levels. Sorted in tree order.
 */
export function validParents(groups: readonly MonitoringGroup[], self?: MonitoringGroup): MonitoringGroup[] {
  const below = self ? descendantsOf(groups, self.id) : new Set<string>();
  let height = 0;
  if (self) {
    for (const g of groups) if (below.has(g.id)) height = Math.max(height, g.depth - self.depth);
  }
  return groups
    .filter((g) => g.id !== self?.id && !below.has(g.id) && g.depth + 1 + height <= MAX_GROUP_DEPTH)
    .sort(comparePaths);
}

/**
 * isFolder: a group with no selector and no members of its own only holds
 * other groups (spec "Folder groups"). A child placed under one defaults
 * to Independent, since "Only hosts of the parent group" would be empty.
 */
export function isFolder(g: Pick<MonitoringGroup, 'selector' | 'direct_count'>): boolean {
  return g.selector.trim() === '' && g.direct_count === 0;
}
