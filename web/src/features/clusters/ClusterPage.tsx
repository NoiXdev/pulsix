import { useState } from 'react';
import { Link, useNavigate, useParams } from '@tanstack/react-router';
import { useCluster, useDeleteCluster } from '../../api/hooks/useClusters.ts';
import { Button } from '../../ui/button.tsx';
import { useConfirm } from '../../ui/confirmContext.ts';
import { useOrg } from '../../api/hooks/useOrgs.ts';
import type { ClusterNode, ClusterView, VirtStorage } from '../../api/types.ts';
import { Pill, Tag } from '../../ui/badge.tsx';
import { Section, SidebarFacts } from '../../ui/detail-layout.tsx';
import { QueryLoading } from '../../ui/QueryState.tsx';
import { Card, GridRow } from '../../ui/table.tsx';
import { useQueryGuard } from '../../ui/useQueryGuard.tsx';
import { may } from '../../lib/roles.ts';
import { useFormat } from '../../i18n/format.ts';
import { useT } from '../../i18n/useT.ts';
import { HostAlertsCard } from '../alerts/HostAlertsCard.tsx';
import { GuestTable } from './GuestTable.tsx';
import { bytes, labelOf, percent } from './format.ts';

/** ClusterPage is one cluster (backlog 3.133): its nodes, its guests with
 * the node each runs on now, its storages per node, and the Proxmox VE
 * state (quorum, high availability, Ceph, replication) as the last
 * reporting node saw it. */
export function ClusterPage() {
  const { org, id } = useParams({ strict: false }) as { org: string; id: string };
  const t = useT();
  const c = t.clusters;
  const orgInfo = useOrg(org);
  const canRead = may(orgInfo.data?.org.role, 'hosts.read');
  const role = orgInfo.data?.org.role;
  const cluster = useCluster(org, id, !!orgInfo.data && canRead);
  const orgGuard = useQueryGuard(orgInfo);
  const guard = useQueryGuard(cluster);
  if (orgGuard) return orgGuard;
  if (!orgInfo.data) return <QueryLoading />;
  if (!canRead) return <p className="text-sm text-muted-foreground">{c.noAccess}</p>;
  if (guard) return guard;
  if (!cluster.data) return <QueryLoading />;
  const v = cluster.data;
  return (
    <div className="flex flex-col gap-8">
      <div className="flex flex-col gap-2">
        <div className="flex items-center gap-3">
          <h1 className="text-xl font-semibold">{v.cluster.name}</h1>
          <Tag>{labelOf(c.kind, v.cluster.kind)}</Tag>
          {v.cluster.standalone && <Tag>{c.standalone}</Tag>}
          {/* nodes lists the last-reported members too; the count of
              nodes with a Pulsix host is what says nobody reports. */}
          {v.cluster.nodes === 0 && <Pill tone="unknown">{c.noNodesReporting}</Pill>}
          {v.cluster.nodes === 0 && may(role, 'hosts.write') && <DeleteClusterButton org={org} id={id} name={v.cluster.name} />}
        </div>
        <span className="text-[13px] text-muted-foreground">
          {c.membersOnline(v.cluster.members_online, v.cluster.members)} · {c.guestsRunning(v.cluster.guests_running, v.cluster.guests)}
        </span>
      </div>
      <Section id="alerts" title={c.panels.alerts}>
        <HostAlertsCard org={org} hostId="" clusterId={id} canRead={may(role, 'checks.read')} canWrite={may(role, 'alerts.handle')} />
      </Section>
      <Section id="nodes" title={c.panels.nodes}>
        <NodeTable org={org} nodes={v.nodes ?? []} />
      </Section>
      <Section id="guests" title={c.panels.guests}>
        <GuestTable org={org} guests={v.guests ?? []} showNode />
      </Section>
      <Section id="storages" title={c.panels.storages}>
        <StorageTable storages={v.storages ?? []} />
      </Section>
      <Section id="proxmox" title={c.panels.proxmox}>
        <ProxmoxPanel view={v} />
      </Section>
    </div>
  );
}

const NODE_COLUMNS = 'minmax(8rem,1fr) 7rem 7rem 9rem minmax(10rem,1.5fr)';

function NodeTable({ org, nodes }: { org: string; nodes: ClusterNode[] }) {
  const c = useT().clusters;
  return (
    <Card>
      <GridRow columns={NODE_COLUMNS} className="text-[11px] font-semibold tracking-wide text-muted-foreground uppercase">
        <span>{c.columns.node}</span>
        <span>{c.columns.state}</span>
        <span>{c.columns.version}</span>
        <span>{c.columns.updates}</span>
        <span>{c.columns.host}</span>
      </GridRow>
      {nodes.map((n) => (
        <GridRow key={n.name} columns={NODE_COLUMNS} className="text-[13px]">
          <span className="truncate font-medium">{n.name}</span>
          <span>
            {n.online == null ? <Pill tone="unknown">{c.unknown}</Pill> : n.online ? <Pill tone="ok">{c.online}</Pill> : <Pill tone="crit">{c.offline}</Pill>}
          </span>
          <span>{n.state.version || '—'}</span>
          <span>{n.state.updates_pending ?? '—'}</span>
          <span className="truncate">
            {n.host_id ? (
              <Link to="/o/$org/hosts/$id" params={{ org, id: n.host_id }} className="text-[var(--px-accent)] hover:underline">
                {n.host_name || n.host_id}
              </Link>
            ) : (
              <span className="text-muted-foreground">{c.noHost}</span>
            )}
          </span>
        </GridRow>
      ))}
    </Card>
  );
}

const STORAGE_COLUMNS = 'minmax(8rem,1fr) 7rem minmax(8rem,1fr) 7rem minmax(12rem,1.5fr)';

function StorageTable({ storages }: { storages: VirtStorage[] }) {
  const c = useT().clusters;
  const fmt = useFormat();
  return (
    <Card>
      <GridRow columns={STORAGE_COLUMNS} className="text-[11px] font-semibold tracking-wide text-muted-foreground uppercase">
        <span>{c.columns.storage}</span>
        <span>{c.columns.type}</span>
        <span>{c.columns.node}</span>
        <span>{c.columns.state}</span>
        <span>{c.columns.usage}</span>
      </GridRow>
      {storages.map((s) => (
        <GridRow key={`${s.node_host_id}/${s.name}`} columns={STORAGE_COLUMNS} className="text-[13px]">
          <span className="truncate font-medium">{s.name}</span>
          <span>
            {s.type}
            {s.shared && <span className="text-muted-foreground"> · {c.shared}</span>}
          </span>
          <span className="truncate">{s.node_name}</span>
          <span>{s.active ? <Pill tone="ok">{c.online}</Pill> : <Pill tone="crit">{c.inactive}</Pill>}</span>
          <span>
            {s.active && s.total_bytes > 0
              ? `${percent(fmt, s.used_bytes / s.total_bytes)} · ${bytes(fmt, s.used_bytes)} / ${bytes(fmt, s.total_bytes)}`
              : '—'}
          </span>
        </GridRow>
      ))}
    </Card>
  );
}

function ProxmoxPanel({ view }: { view: ClusterView }) {
  const c = useT().clusters;
  const fmt = useFormat();
  const p = view.proxmox;
  const jobs = (view.nodes ?? []).flatMap((n) => n.state.replication ?? []);
  return (
    <div className="flex flex-col gap-2">
      <SidebarFacts
        items={[
          {
            label: c.proxmox.quorum,
            value: p.quorate == null ? c.standalone : p.quorate ? <Pill tone="ok">{c.quorate}</Pill> : <Pill tone="crit">{c.notQuorate}</Pill>,
          },
          { label: c.proxmox.ha, value: c.proxmox.haResources(p.ha_resources, p.ha_errors) },
          { label: c.proxmox.ceph, value: p.ceph_health || c.proxmox.noCeph },
          {
            label: c.proxmox.replication,
            value:
              jobs.length === 0 ? (
                c.proxmox.noReplication
              ) : (
                <ul className="flex flex-col gap-1">
                  {jobs.map((j) => (
                    <li key={j.id}>
                      {c.proxmox.replicationJob(j.id, j.target)}
                      {j.last_sync && <span className="text-muted-foreground"> · {fmt.relative(j.last_sync)}</span>}
                      {j.fail_count > 0 && <span className="text-[var(--px-crit)]"> · {c.proxmox.failed(j.fail_count)}</span>}
                    </li>
                  ))}
                </ul>
              ),
          },
        ]}
      />
      <span className="text-[11px] text-muted-foreground">
        {c.proxmox.reportedBy(p.reported_by)} · {fmt.relative(p.reported_at)}
      </span>
    </div>
  );
}

/** DeleteClusterButton deletes a cluster no node reports into any more
 * (backlog 3.133a fix round 2): after a confirmation that says its alert
 * history, routes and windows go with it. */
function DeleteClusterButton({ org, id, name }: { org: string; id: string; name: string }) {
  const c = useT().clusters;
  const confirm = useConfirm();
  const remove = useDeleteCluster(org);
  const navigate = useNavigate();
  const [error, setError] = useState<string | null>(null);
  async function onDelete() {
    if (!(await confirm({ title: c.deleteTitle(name), message: c.deleteWarning, confirmLabel: c.delete, destructive: true }))) return;
    setError(null);
    try {
      await remove.mutateAsync(id);
      void navigate({ to: '/o/$org/clusters', params: { org } });
    } catch (err) {
      setError(err instanceof Error ? err.message : c.deleteFailed);
    }
  }
  return (
    <>
      <Button type="button" variant="destructive" disabled={remove.isPending} onClick={() => void onDelete()}>
        {c.delete}
      </Button>
      {error && (
        <p role="alert" className="text-xs text-destructive">
          {error}
        </p>
      )}
    </>
  );
}
