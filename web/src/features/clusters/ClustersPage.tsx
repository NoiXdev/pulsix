import { Link, useParams } from '@tanstack/react-router';
import { useClusters } from '../../api/hooks/useClusters.ts';
import { useOrg } from '../../api/hooks/useOrgs.ts';
import type { ClusterSummary } from '../../api/types.ts';
import { Pill, Tag } from '../../ui/badge.tsx';
import { QueryLoading } from '../../ui/QueryState.tsx';
import { Card, GridRow } from '../../ui/table.tsx';
import { useQueryGuard } from '../../ui/useQueryGuard.tsx';
import { may } from '../../lib/roles.ts';
import { useT } from '../../i18n/useT.ts';
import { labelOf } from './format.ts';

const COLUMNS = 'minmax(12rem,2fr) 9rem 10rem 10rem 8rem';

/** ClustersPage lists the organization's virtualization clusters (backlog
 * 3.133): each with its kind, its members and how many are online, its
 * guests and how many run, and its quorum. Read with hosts.read. */
export function ClustersPage() {
  const { org } = useParams({ strict: false }) as { org: string };
  const t = useT();
  const c = t.clusters;
  const orgInfo = useOrg(org);
  const canRead = may(orgInfo.data?.org.role, 'hosts.read');
  const list = useClusters(org, !!orgInfo.data && canRead);
  const orgGuard = useQueryGuard(orgInfo);
  const listGuard = useQueryGuard(list);
  if (orgGuard) return orgGuard;
  if (!orgInfo.data) return <QueryLoading />;
  if (!canRead) return <p className="text-sm text-muted-foreground">{c.noAccess}</p>;
  if (listGuard) return listGuard;
  if (!list.data) return <QueryLoading />;
  const clusters = list.data?.clusters ?? [];
  return (
    <>
      <div className="flex flex-col gap-2">
        <h1 className="text-xl font-semibold">{c.title}</h1>
        <span className="text-[13px] text-muted-foreground">{c.summary}</span>
      </div>
      {clusters.length === 0 ? (
        <p className="text-sm text-muted-foreground">{c.empty}</p>
      ) : (
        <Card>
          <GridRow columns={COLUMNS} className="text-[11px] font-semibold tracking-wide text-muted-foreground uppercase">
            <span>{c.columns.cluster}</span>
            <span>{c.columns.nodes}</span>
            <span>{c.columns.guests}</span>
            <span>{c.columns.quorum}</span>
            <span />
          </GridRow>
          {clusters.map((cl) => (
            <ClusterRow key={cl.id} org={org} cluster={cl} />
          ))}
        </Card>
      )}
    </>
  );
}

function ClusterRow({ org, cluster }: { org: string; cluster: ClusterSummary }) {
  const c = useT().clusters;
  return (
    <GridRow columns={COLUMNS} className="text-[13px]">
      <Link to="/o/$org/clusters/$id" params={{ org, id: cluster.id }} className="truncate font-medium hover:text-primary">
        {cluster.name}
      </Link>
      <span>
        {/* Backlog 3.133a fix round 1 (I2): a cluster kept for its alerts,
            routes or windows after its last node left. */}
        {cluster.nodes === 0 ? <Pill tone="unknown">{c.noNodesReporting}</Pill> : c.membersOnline(cluster.members_online, cluster.members)}
      </span>
      <span>{c.guestsRunning(cluster.guests_running, cluster.guests)}</span>
      <span>
        {cluster.standalone || cluster.quorate == null ? (
          <span className="text-muted-foreground">{c.standalone}</span>
        ) : cluster.quorate ? (
          <Pill tone="ok">{c.quorate}</Pill>
        ) : (
          <Pill tone="crit">{c.notQuorate}</Pill>
        )}
      </span>
      <span>
        <Tag>{labelOf(c.kind, cluster.kind)}</Tag>
      </span>
    </GridRow>
  );
}
