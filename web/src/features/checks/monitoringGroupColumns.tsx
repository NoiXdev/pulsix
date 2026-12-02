import { ChevronDown, ChevronRight } from 'lucide-react';
import { Tag } from '../../ui/badge.tsx';
import type { DataListColumn } from '../../ui/data-list/index.ts';
import type { MonitoringGroup } from '../../api/types.ts';
import type { Messages } from '../../i18n/types.ts';

/** The tree's state the group column renders (backlog 4.1a). */
export interface GroupTreeControls {
  /** The ids of groups that have children. */
  parents: ReadonlySet<string>;
  collapsed: ReadonlySet<string>;
  toggle: (id: string) => void;
  /** Each group's place in tree order (groupTree's comparePaths). */
  ranks: ReadonlyMap<string, number>;
}

/**
 * monitoringGroupColumns is every column the monitoring groups list offers
 * (list id `monitoring-groups`), sorted in the browser. A group opens
 * nothing (there is no group page here), so the name is plain text. The
 * group column sorts by the full path, so the default order is the tree:
 * a parent right before its children, indented by depth, with a toggle
 * that folds its subtree away.
 */
export function monitoringGroupColumns(t: Messages, tree?: GroupTreeControls): DataListColumn<MonitoringGroup>[] {
  const c = t.checks.groups.columns;
  return [
    {
      id: 'group',
      label: c.group,
      width: 'minmax(0, 0.9fr)',
      sortKey: 'name',
      sortValue: (r) => tree?.ranks.get(r.id) ?? r.name,
      required: true,
      defaultVisible: true,
      render: (r) => {
        const indent = { paddingLeft: `${(r.depth - 1) * 16}px` };
        const hasChildren = tree?.parents.has(r.id) ?? false;
        const open = !tree?.collapsed.has(r.id);
        return (
          <span className="flex min-w-0 items-center gap-1" style={indent} data-depth={r.depth}>
            {hasChildren ? (
              <button
                type="button"
                className="shrink-0 rounded text-muted-foreground hover:text-foreground"
                aria-expanded={open}
                aria-label={open ? t.checks.groups.tree.collapse(r.name) : t.checks.groups.tree.expand(r.name)}
                onClick={(e) => {
                  e.stopPropagation();
                  tree?.toggle(r.id);
                }}
              >
                {open ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
              </button>
            ) : (
              <span className="inline-block w-[14px] shrink-0" aria-hidden />
            )}
            <span className="block truncate font-medium">{r.name}</span>
          </span>
        );
      },
    },
    {
      id: 'selector',
      label: c.selector,
      width: 'minmax(0, 1.4fr)',
      sortKey: 'selector',
      sortValue: (r) => r.selector,
      defaultVisible: true,
      // An empty selector is a group of hand-picked hosts (backlog 4.1),
      // or a folder of child groups (backlog 4.1a).
      render: (r) =>
        r.selector === '' ? (
          <span className="block truncate text-xs italic text-muted-foreground">{tree?.parents.has(r.id) && r.direct_count === 0 ? t.checks.groups.folder : t.checks.groups.manualOnly}</span>
        ) : (
          <Tag className="truncate">{r.selector}</Tag>
        ),
    },
    {
      id: 'members',
      label: c.members,
      width: '110px',
      sortKey: 'members',
      sortValue: (r) => r.member_count,
      defaultVisible: true,
      // The count includes the child groups' members; the direct count is
      // the hint (spec "GUI").
      render: (r) => (
        <span title={t.checks.groups.directHint(r.direct_count)}>
          {r.member_count}
          {r.member_count !== r.direct_count && <span className="ml-1 text-[11px] text-muted-foreground">{t.checks.groups.directShort(r.direct_count)}</span>}
        </span>
      ),
    },
    {
      id: 'priority',
      label: c.priority,
      width: '90px',
      sortKey: 'priority',
      sortValue: (r) => r.priority,
      defaultVisible: true,
      render: (r) => <span>{r.priority}</span>,
    },
  ];
}
