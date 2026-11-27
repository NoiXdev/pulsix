import { Link } from '@tanstack/react-router';
import type { Guest } from '../../api/types.ts';
import { Pill, Tag } from '../../ui/badge.tsx';
import { Card, GridRow } from '../../ui/table.tsx';
import { useFormat } from '../../i18n/format.ts';
import { useT } from '../../i18n/useT.ts';
import { bytes, labelOf, percent, statusTone } from './format.ts';

/**
 * GuestTable lists guests (backlog 3.133): type and ID, name, state, the
 * node it runs on (the cluster page), CPU and memory against its limits,
 * the last backup, and the link to the guest's own Pulsix host.
 */
export function GuestTable({ org, guests, showNode }: { org: string; guests: Guest[]; showNode: boolean }) {
  const t = useT();
  const fmt = useFormat();
  const c = t.clusters;
  const columns = showNode
    ? 'minmax(10rem,2fr) 8rem 7rem 8rem 9rem 9rem minmax(8rem,1.5fr)'
    : 'minmax(10rem,2fr) 8rem 8rem 9rem 9rem minmax(8rem,1.5fr)';
  return (
    <Card>
      <GridRow columns={columns} className="text-[11px] font-semibold tracking-wide text-muted-foreground uppercase">
        <span>{c.columns.guest}</span>
        <span>{c.columns.state}</span>
        {showNode && <span>{c.columns.node}</span>}
        <span>{c.columns.cpu}</span>
        <span>{c.columns.memory}</span>
        <span>{c.columns.backup}</span>
        <span>{c.columns.host}</span>
      </GridRow>
      {guests.map((g) => (
        <GridRow key={`${g.type}/${g.id}`} columns={columns} className="text-[13px]">
          <span className="flex min-w-0 items-center gap-2">
            <Tag>{labelOf(c.guestType, g.type)}</Tag>
            <span className="font-mono text-muted-foreground">{g.id}</span>
            <span className="truncate font-medium">{g.name}</span>
          </span>
          <span className="flex flex-col items-start gap-0.5">
            <Pill tone={statusTone(g)}>{g.status}</Pill>
            {g.should_run && g.status !== 'running' && <span className="text-[11px] text-muted-foreground">{c.shouldRun}</span>}
          </span>
          {showNode && <span className="truncate">{g.node_name}</span>}
          <span>{g.status === 'running' ? c.cpuOfCores(percent(fmt, g.cpu), g.cpus) : g.cpus > 0 ? c.cores(g.cpus) : '—'}</span>
          <span>{g.memory_max_bytes > 0 ? `${bytes(fmt, g.memory_bytes)} / ${bytes(fmt, g.memory_max_bytes)}` : '—'}</span>
          <span title={g.last_backup ? fmt.dateTime(g.last_backup) : undefined}>
            {g.last_backup ? fmt.relative(g.last_backup) : <span className="text-muted-foreground">{c.noBackup}</span>}
          </span>
          <span className="truncate">
            <GuestLink org={org} guest={g} />
          </span>
        </GridRow>
      ))}
    </Card>
  );
}

function GuestLink({ org, guest }: { org: string; guest: Guest }) {
  const c = useT().clusters;
  if (guest.link === 'linked' && guest.linked_host_id) {
    return (
      <Link to="/o/$org/hosts/$id" params={{ org, id: guest.linked_host_id }} className="text-[var(--px-accent)] hover:underline">
        {guest.linked_host_name || guest.linked_host_id}
      </Link>
    );
  }
  if (guest.link === 'ambiguous') return <span title={c.link.ambiguousTitle}>{c.link.ambiguous}</span>;
  if (guest.link === 'contested') return <span title={c.link.contestedTitle}>{c.link.contested}</span>;
  return <span className="text-muted-foreground">{c.link.none}</span>;
}
