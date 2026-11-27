import { Link } from '@tanstack/react-router';
import { useHostVirtualization, useTurnOnProxmox } from '../../api/hooks/useClusters.ts';
import { Button } from '../../ui/button.tsx';
import { DisabledHint, Section } from '../../ui/detail-layout.tsx';
import { useToast } from '../../ui/toastContext.ts';
import { useT } from '../../i18n/useT.ts';
import { GuestTable } from '../clusters/GuestTable.tsx';
import { labelOf } from '../clusters/format.ts';

/**
 * HostVirtualizationSection is a host page's part of the virtualization
 * clusters (backlog 3.133): on a Proxmox VE node, its cluster and its
 * guests as rows; on a host that runs in a guest, where that guest runs
 * now; an ambiguous link; and, on a node without the check, the offer to
 * turn Proxmox monitoring on (checks.write). Renders nothing for a host
 * that is none of these.
 */
export function HostVirtualizationSection({ org, hostId, canRead, canWrite }: { org: string; hostId: string; canRead: boolean; canWrite: boolean }) {
  const t = useT();
  const c = t.clusters;
  const toast = useToast();
  const q = useHostVirtualization(org, hostId, canRead);
  const turnOn = useTurnOnProxmox(org, hostId);
  const v = q.data;
  if (!v) return null;
  const parts = [];
  if (v.proxmox_detected && canWrite) {
    parts.push(
      <DisabledHint
        key="hint"
        title={c.host.hintTitle}
        body={c.host.hintBody}
        action={
          <Button
            variant="primary"
            disabled={turnOn.isPending}
            onClick={() =>
              turnOn.mutate(undefined, {
                onSuccess: () => toast.show(c.host.hintDone),
                onError: (e) => toast.show(e instanceof Error ? e.message : String(e), 'destructive'),
              })
            }
          >
            {c.host.hintAction}
          </Button>
        }
      />,
    );
  }
  if (v.guest) {
    const g = v.guest;
    parts.push(
      <p key="guest" className="text-[13px]">
        {c.host.runsOn}{' '}
        <Link to="/o/$org/hosts/$id" params={{ org, id: g.node_host_id }} className="font-medium text-[var(--px-accent)] hover:underline">
          {g.node_name}
        </Link>{' '}
        {c.host.inCluster}{' '}
        <Link to="/o/$org/clusters/$id" params={{ org, id: g.cluster_id }} className="font-medium text-[var(--px-accent)] hover:underline">
          {g.cluster_name}
        </Link>{' '}
        <span className="text-muted-foreground">
          ({labelOf(c.guestType, g.type)} {g.guest_id})
        </span>
      </p>,
    );
  } else if (v.ambiguous) {
    parts.push(
      <p key="ambiguous" className="text-[13px] text-muted-foreground">
        {c.host.ambiguous}
      </p>,
    );
  }
  if (v.node) {
    const n = v.node;
    parts.push(
      <div key="node" className="flex flex-col gap-3">
        <p className="text-[13px]">
          {c.host.nodeOf}{' '}
          <Link to="/o/$org/clusters/$id" params={{ org, id: n.cluster_id }} className="font-medium text-[var(--px-accent)] hover:underline">
            {n.cluster_name}
          </Link>
          {n.state.version && <span className="text-muted-foreground"> · Proxmox VE {n.state.version}</span>}
        </p>
        {(n.guests ?? []).length === 0 ? (
          <p className="text-[13px] text-muted-foreground">{c.host.noGuests}</p>
        ) : (
          <GuestTable org={org} guests={n.guests ?? []} showNode={false} />
        )}
      </div>,
    );
  }
  if (parts.length === 0) return null;
  return (
    <Section id="virtualization" title={c.host.section}>
      {parts}
    </Section>
  );
}
