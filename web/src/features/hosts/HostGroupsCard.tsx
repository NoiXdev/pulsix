import { Card } from '../../ui/table.tsx';
import { Tag } from '../../ui/badge.tsx';
import { useHostMonitoringGroups } from '../../api/hooks/useChecks.ts';
import { useT } from '../../i18n/useT.ts';
import { pathLabel } from '../checks/groupTree.ts';

/**
 * HostGroupsCard lists the monitoring groups a host is in, each by its
 * path (backlog 4.1a). A host in a child group is in every ancestor too,
 * so the ancestors are listed with it: whatever is bound to them reaches
 * the host. Same gate as the checks: `checks.read`.
 */
export function HostGroupsCard({ org, hostId, canRead }: { org: string; hostId: string; canRead: boolean }) {
  const t = useT();
  const c = t.hosts.groupsCard;
  const query = useHostMonitoringGroups(org, hostId, canRead);
  const groups = query.data?.groups ?? [];
  return (
    <Card className="p-4">
      <h3 className="mb-1 text-[13px] font-semibold">{c.title}</h3>
      {!canRead && <p className="text-xs text-muted-foreground">{c.noAccess}</p>}
      {canRead && query.isError && (
        <p role="alert" className="text-xs text-destructive">
          {c.readFailed}
        </p>
      )}
      {canRead && query.isPending && <p className="text-xs text-muted-foreground">{t.common.loading}</p>}
      {canRead && query.data && groups.length === 0 && <p className="text-xs text-muted-foreground">{c.none}</p>}
      {canRead && groups.length > 0 && (
        <>
          <p className="mb-2 text-[11px] text-muted-foreground">{c.hint}</p>
          <ul aria-label={c.title} className="flex flex-wrap gap-1.5">
            {groups.map((g) => (
              <li key={g.id}>
                <Tag>{pathLabel(g)}</Tag>
              </li>
            ))}
          </ul>
        </>
      )}
    </Card>
  );
}
