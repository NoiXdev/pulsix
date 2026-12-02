import { describe, expect, it } from 'vitest';
import type { MonitoringGroup } from '../../api/types.ts';
import { descendantsOf, isFolder, pathLabel, treeSortKey, validParents, visibleRows } from './groupTree.ts';

function group(id: string, name: string, parent: MonitoringGroup | null, over: Partial<MonitoringGroup> = {}): MonitoringGroup {
  return {
    id, name, selector: 'role=x', priority: 0, created_at: '', updated_at: '',
    parent_id: parent?.id, membership_mode: parent ? 'within_parent' : undefined,
    depth: parent ? parent.depth + 1 : 1, path: parent ? [...(parent.path ?? []), parent.name] : [],
    member_count: 0, direct_count: 0, ...over,
  };
}

const linux = group('l', 'Linux', null);
const build = group('b', 'Build', linux);
const deep = group('d', 'Deep', build);
const other = group('o', 'Other', null, { selector: '' });

describe('groupTree', () => {
  it('sorts into tree order by path', () => {
    const sorted = [other, deep, linux, build].sort((a, b) => treeSortKey(a).localeCompare(treeSortKey(b)));
    expect(sorted.map((g) => g.name)).toEqual(['Linux', 'Build', 'Deep', 'Other']);
    expect(pathLabel(deep)).toBe('Linux / Build / Deep');
  });

  it('hides the groups under a collapsed one', () => {
    const all = [linux, build, deep, other];
    expect(descendantsOf(all, 'l')).toEqual(new Set(['b', 'd']));
    expect(visibleRows(all, new Set(['l'])).map((g) => g.id)).toEqual(['l', 'o']);
    expect(visibleRows(all, new Set())).toHaveLength(4);
  });

  it('offers only parents that keep the tree whole and five levels deep', () => {
    const all = [linux, build, deep, other];
    // Linux cannot go under itself or its descendants.
    expect(validParents(all, linux).map((g) => g.id)).toEqual(['o']);
    // A new group may go anywhere above the fifth level.
    expect(validParents(all).map((g) => g.id)).toEqual(['l', 'b', 'd', 'o']);
    const l4 = group('4', 'L4', deep);
    const l5 = group('5', 'L5', l4);
    expect(validParents([...all, l4, l5]).map((g) => g.id)).not.toContain('5');
    // Moving Build (height 1) under L4 would make six levels.
    expect(validParents([...all, l4, l5], build).map((g) => g.id)).not.toContain('4');
  });

  it('calls an empty group without members a folder', () => {
    expect(isFolder(other)).toBe(true);
    expect(isFolder(linux)).toBe(false);
    expect(isFolder({ selector: '', direct_count: 2 })).toBe(false);
  });
});
