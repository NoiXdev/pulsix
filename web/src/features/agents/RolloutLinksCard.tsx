import { useState } from 'react';
import { Copy, Link2 } from 'lucide-react';
import { Button } from '../../ui/button.tsx';
import { Pill, type Tone } from '../../ui/badge.tsx';
import { useConfirm } from '../../ui/confirmContext.ts';
import { useCopy } from '../../ui/useCopy.ts';
import { useToast } from '../../ui/toastContext.ts';
import { useRevokeRolloutLink, useRolloutLinks, useRolloutStatus } from '../../api/hooks/useRollout.ts';
import { useT } from '../../i18n/useT.ts';
import { useFormat } from '../../i18n/format.ts';
import { RolloutLinkDialog } from './RolloutLinkDialog.tsx';

const STATE_TONE: Record<string, Tone> = { active: 'ok', full: 'warn', expired: 'unknown', revoked: 'unknown' };

/** RolloutLinksCard manages the organization's rollout links (backlog
 * 3.137b) for members with hosts.write: each link's state, its enrolled
 * and waiting devices, its URL to copy, and revoking it. It says whether
 * the rollout pages ride this web interface's address or a port of their
 * own (owner decision 2), and why links cannot be created when rollout is
 * unavailable. */
export function RolloutLinksCard({ org, orgName }: { org: string; orgName: string }) {
  const t = useT();
  const m = t.rollout.links;
  const fmt = useFormat();
  const copy = useCopy();
  const confirm = useConfirm();
  const toast = useToast();
  const status = useRolloutStatus(org);
  const links = useRolloutLinks(org);
  const revoke = useRevokeRolloutLink(org);
  const [creating, setCreating] = useState(false);
  const st = status.data?.rollout;
  const list = links.data?.links ?? [];

  async function onRevoke(id: string, name: string) {
    if (!(await confirm({ message: m.revokeConfirm(name), confirmLabel: m.revoke, destructive: true }))) return;
    try {
      await revoke.mutateAsync(id);
      toast.show(m.revoked);
    } catch (err) {
      toast.show(err instanceof Error ? err.message : m.revokeFailed, 'destructive');
    }
  }

  return (
    <section aria-labelledby="rollout-links-title" className="rounded-lg border border-border bg-card p-4">
      <div className="flex items-start justify-between gap-3">
        <div>
          <h2 id="rollout-links-title" className="text-sm font-semibold">
            {m.title}
          </h2>
          <p className="mt-1 text-xs text-muted-foreground">{m.description}</p>
        </div>
        <Button variant="primary" disabled={!st?.available} onClick={() => setCreating(true)}>
          <Link2 size={14} /> {m.newLink}
        </Button>
      </div>
      {st && !st.available && st.reason && <p className="mt-2 text-xs text-[var(--px-warn)]">{m.unavailable[st.reason]}</p>}
      {st?.available && <p className="mt-2 text-xs text-muted-foreground">{st.separate_listener ? m.separateListener : m.mainListener}</p>}
      {list.length === 0 ? (
        <p className="mt-3 text-xs text-muted-foreground">{links.isLoading ? '…' : m.empty}</p>
      ) : (
        <ul className="mt-3 flex flex-col divide-y divide-border">
          {list.map((l) => (
            <li key={l.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 py-2 text-xs">
              <span className="font-medium">{l.name}</span>
              <span className="text-muted-foreground">{l.display_name}</span>
              <Pill tone={STATE_TONE[l.state] ?? 'unknown'}>{m.state[l.state] ?? l.state}</Pill>
              <span>{m.devices(l.devices_enrolled, l.max_devices)}</span>
              {l.waiting > 0 && <Pill tone="warn">{m.waiting(l.waiting)}</Pill>}
              <span className="text-muted-foreground">{l.needs_approval ? m.approval : m.noApproval}</span>
              {l.allow_probing && <span className="text-muted-foreground">{m.probing}</span>}
              {l.state === 'active' && <span className="text-muted-foreground">{m.expires(fmt.dateTime(l.expires_at))}</span>}
              <span className="ml-auto inline-flex gap-2">
                {l.state !== 'revoked' && (
                  <Button type="button" variant="ghost" aria-label={`${m.copy}: ${l.name}`} onClick={() => void copy(l.url, m.copied)}>
                    <Copy size={13} /> {m.copy}
                  </Button>
                )}
                {l.state !== 'revoked' && (
                  <Button type="button" disabled={revoke.isPending} onClick={() => void onRevoke(l.id, l.name)}>
                    {m.revoke}
                  </Button>
                )}
              </span>
            </li>
          ))}
        </ul>
      )}
      {creating && <RolloutLinkDialog org={org} orgName={orgName} onClose={() => setCreating(false)} />}
    </section>
  );
}
