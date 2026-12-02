import { useState } from 'react';
import { Button } from '../../ui/button.tsx';
import { Dialog } from '../../ui/dialog.tsx';
import { Select } from '../../ui/Select.tsx';
import { Tag } from '../../ui/badge.tsx';
import { useT } from '../../i18n/useT.ts';
import { useHosts } from '../../api/hooks/useHosts.ts';
import { useMonitoringGroupMemberWrites, useMonitoringGroupMembers } from '../../api/hooks/useChecks.ts';
import type { MonitoringGroup, MonitoringGroupHost } from '../../api/types.ts';
import { StatusPagesCard } from '../statuspages/StatusPagesCard.tsx';

// The search <input> stays a plain text field, as in HostPicker.
const SEARCH = 'h-8 w-full rounded-md border border-border bg-background px-2 text-xs text-foreground disabled:opacity-50';

/**
 * GroupMembersDialog lists a monitoring group's hosts and why each is
 * listed — the selector matches it, it was added by hand, or it was
 * excluded by hand (backlog 4.1), or it comes through a child group, named
 * (backlog 4.1a) — and lets a writer add or exclude a
 * host or remove its entry. Each change is saved at once: there is no form
 * to submit, unlike the group's own editor. Monitoring groups have no page
 * of their own, so the group's Status pages card (backlog 5.4) sits here,
 * for a member who reads status pages.
 */
export function GroupMembersDialog({
  org, group, canWrite, statusPages, onClose,
}: {
  org: string;
  group: MonitoringGroup;
  canWrite: boolean;
  /** Whether the caller reads and writes status pages; absent shows no card. */
  statusPages?: { canRead: boolean; canWrite: boolean };
  onClose: () => void;
}) {
  const t = useT();
  const m = t.checks.groups.members;
  const members = useMonitoringGroupMembers(org, group.id);
  const writes = useMonitoringGroupMemberWrites(org, group.id);
  const [error, setError] = useState<string | null>(null);
  const busy = writes.set.isPending || writes.remove.isPending;

  async function run(write: () => Promise<unknown>) {
    setError(null);
    try {
      await write();
    } catch (err) {
      setError(err instanceof Error ? err.message : m.writeFailed);
    }
  }
  const setMode = (hostId: string, mode: 'added' | 'excluded') => run(() => writes.set.mutateAsync({ hostId, mode }));
  const removeEntry = (hostId: string) => run(() => writes.remove.mutateAsync(hostId));

  const hosts = members.data?.hosts ?? [];
  return (
    <Dialog open onClose={onClose} title={m.title(group.name)} size="wide">
      <div className="flex flex-col gap-3">
        <p className="text-xs text-muted-foreground">{m.intro}</p>
        {canWrite && <MemberPicker org={org} busy={busy} onSet={(id, mode) => void setMode(id, mode)} />}
        {error && (
          <p role="alert" className="text-xs text-[var(--px-crit)]">
            {error}
          </p>
        )}
        {members.isPending && <span className="text-[11px] text-muted-foreground">{m.loading}</span>}
        {members.isError && (
          <p role="alert" className="text-xs text-[var(--px-crit)]">
            {m.loadFailed}
          </p>
        )}
        {members.data && (
          <>
            <span className="text-xs font-semibold">{m.count(members.data.count)}</span>
            {hosts.length === 0 ? (
              <p className="text-xs text-muted-foreground">{m.empty}</p>
            ) : (
              <ul aria-label={m.label} className="flex max-h-80 flex-col divide-y divide-border overflow-auto rounded-md border border-border">
                {hosts.map((h) => (
                  <MemberRow key={h.id} host={h} canWrite={canWrite} busy={busy} onSet={setMode} onRemove={removeEntry} />
                ))}
              </ul>
            )}
          </>
        )}
        {statusPages?.canRead && <StatusPagesCard org={org} target={{ kind: 'group', groupId: group.id }} canWrite={statusPages.canWrite} />}
        <div className="flex justify-end">
          <Button type="button" variant="ghost" onClick={onClose}>
            {m.close}
          </Button>
        </div>
      </div>
    </Dialog>
  );
}

function MemberRow({
  host, canWrite, busy, onSet, onRemove,
}: {
  host: MonitoringGroupHost;
  canWrite: boolean;
  busy: boolean;
  onSet: (hostId: string, mode: 'added' | 'excluded') => void;
  onRemove: (hostId: string) => void;
}) {
  const t = useT();
  const m = t.checks.groups.members;
  // A filtered host is an added entry the parent group keeps out (backlog
  // 4.1a): not a member, so struck through like an excluded one, and its
  // entry can be removed like any added one.
  const excluded = host.source === 'excluded';
  const struck = excluded || host.source === 'filtered';
  return (
    <li data-source={host.source} className="flex items-center gap-2 px-2 py-1.5 text-xs">
      <span className={struck ? 'min-w-0 flex-1 truncate text-muted-foreground line-through' : 'min-w-0 flex-1 truncate'}>{host.name}</span>
      {!host.monitored && <span className="text-[11px] text-muted-foreground">{m.notMonitored}</span>}
      <Tag>{host.source === 'child' && host.via ? m.via(host.via.name) : m.source[host.source]}</Tag>
      {canWrite && host.source === 'selector' && (
        <Button type="button" variant="ghost" disabled={busy} onClick={() => onSet(host.id, 'excluded')} aria-label={`${m.exclude} ${host.name}`}>
          {m.exclude}
        </Button>
      )}
      {canWrite && (host.source === 'added' || host.source === 'filtered') && (
        <Button type="button" variant="ghost" disabled={busy} onClick={() => onRemove(host.id)} aria-label={`${m.remove} ${host.name}`}>
          {m.remove}
        </Button>
      )}
      {canWrite && excluded && (
        <Button type="button" variant="ghost" disabled={busy} onClick={() => onRemove(host.id)} aria-label={`${m.includeAgain} ${host.name}`}>
          {m.includeAgain}
        </Button>
      )}
    </li>
  );
}

/**
 * MemberPicker chooses any host of the organization — monitored or not,
 * as a selector would match it — to add to or exclude from the group. Like
 * HostPicker it searches through the API rather than filtering one page.
 */
function MemberPicker({ org, busy, onSet }: { org: string; busy: boolean; onSet: (hostId: string, mode: 'added' | 'excluded') => void }) {
  const t = useT();
  const m = t.checks.groups.members;
  const [q, setQ] = useState('');
  const [hostId, setHostId] = useState('');
  const hosts = useHosts(org, { q });
  const listed = hosts.data?.pages.flatMap((p) => p.hosts ?? []) ?? [];

  function pick(mode: 'added' | 'excluded') {
    onSet(hostId, mode);
    setHostId('');
  }

  return (
    <fieldset className="flex flex-col gap-1">
      <legend className="mb-1 text-xs font-medium">{m.pick}</legend>
      <input type="search" aria-label={m.searchLabel} placeholder={m.searchPlaceholder} className={SEARCH} value={q} onChange={(e) => setQ(e.target.value)} />
      <div className="flex items-center gap-2">
        <div className="min-w-0 flex-1">
          <Select aria-label={m.choose} placeholder={m.choose} value={hostId} onChange={setHostId} options={listed.map((h) => ({ value: h.id, label: h.name }))} />
        </div>
        <Button type="button" variant="primary" disabled={busy || hostId === ''} onClick={() => pick('added')}>
          {m.add}
        </Button>
        <Button type="button" disabled={busy || hostId === ''} onClick={() => pick('excluded')}>
          {m.exclude}
        </Button>
      </div>
      {hosts.hasNextPage && <span className="text-[11px] text-muted-foreground">{m.moreMatch}</span>}
    </fieldset>
  );
}
