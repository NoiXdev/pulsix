import { useState, type ReactNode } from 'react';
import { useDeleteMonitoringGroup } from '../../api/hooks/useChecks.ts';
import type { MonitoringGroup } from '../../api/types.ts';
import { useT } from '../../i18n/useT.ts';
import type { RowAction } from '../../ui/data-list/index.ts';
import { useConfirmedDelete } from '../lists/useConfirmedDelete.ts';

/**
 * useMonitoringGroupListActions is the monitoring groups list's row menu:
 * Hosts for every reader (the group's members, backlog 4.1), and Edit and
 * Delete… for a writer. `renderDialog` draws the group dialog an entry or
 * `openNew` opened, `renderMembers` the hosts dialog.
 */
export function useMonitoringGroupListActions(
  org: string,
  canWrite: boolean,
  renderDialog: (group: MonitoringGroup | undefined, onClose: () => void) => ReactNode,
  renderMembers: (group: MonitoringGroup, onClose: () => void) => ReactNode,
): { rowActions: (group: MonitoringGroup) => RowAction[]; dialogs: ReactNode; openNew: () => void; edit?: (row: MonitoringGroup) => void } {
  const t = useT();
  const remove = useDeleteMonitoringGroup(org);
  const [editing, setEditing] = useState<MonitoringGroup | 'new' | null>(null);
  const [members, setMembers] = useState<MonitoringGroup | null>(null);
  const del = useConfirmedDelete<MonitoringGroup>({
    message: (g) => t.checks.groups.deleteConfirm(g.name),
    failed: t.checks.deleteFailed,
    remove: (id) => remove.mutateAsync(id),
  });

  function rowActions(g: MonitoringGroup): RowAction[] {
    const hosts: RowAction = { id: 'hosts', label: t.checks.groups.members.action, onSelect: () => setMembers(g) };
    if (!canWrite) return [hosts];
    return [
      { id: 'edit', label: t.checks.edit, onSelect: () => setEditing(g) },
      hosts,
      { id: 'delete', label: t.checks.deleteItem, destructive: true, onSelect: () => void del.run(g), disabled: del.pending.has(g.id) },
    ];
  }

  return {
    rowActions,
    edit: canWrite ? setEditing : undefined,
    openNew: () => setEditing('new'),
    dialogs: (
      <>
        {editing && renderDialog(editing === 'new' ? undefined : editing, () => setEditing(null))}
        {members && renderMembers(members, () => setMembers(null))}
      </>
    ),
  };
}
