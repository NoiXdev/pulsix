import { Check, X } from 'lucide-react';
import { Button } from '../../ui/button.tsx';
import { useConfirm } from '../../ui/confirmContext.ts';
import { useToast } from '../../ui/toastContext.ts';
import { useDecideDevice, useWaitingDevices } from '../../api/hooks/useRollout.ts';
import { useT } from '../../i18n/useT.ts';
import { useFormat } from '../../i18n/format.ts';

/** WaitingDevicesCard lists the devices a rollout link enrolled that wait
 * for approval (backlog 3.137b), for members who may approve devices (by
 * role or as an extra). Approve starts monitoring a device; reject
 * disconnects its agent and removes it. Its anchor `#waiting` is where a
 * device notification links to. */
export function WaitingDevicesCard({ org }: { org: string }) {
  const t = useT();
  const m = t.rollout.waiting;
  const fmt = useFormat();
  const confirm = useConfirm();
  const toast = useToast();
  const list = useWaitingDevices(org);
  const decide = useDecideDevice(org);
  const devices = list.data?.devices ?? [];

  async function act(hostId: string, name: string, approve: boolean) {
    if (!approve && !(await confirm({ message: m.rejectConfirm(name), confirmLabel: m.reject, destructive: true }))) return;
    try {
      await decide.mutateAsync({ hostId, approve });
      toast.show(approve ? m.approved(name) : m.rejected(name));
    } catch (err) {
      toast.show(err instanceof Error ? err.message : m.failed, 'destructive');
    }
  }

  return (
    <section id="waiting" aria-labelledby="waiting-title" className="rounded-lg border border-border bg-card p-4">
      <h2 id="waiting-title" className="text-sm font-semibold">
        {m.title}
      </h2>
      <p className="mt-1 text-xs text-muted-foreground">{m.description}</p>
      {devices.length === 0 ? (
        <p className="mt-3 text-xs text-muted-foreground">{list.isLoading ? '…' : m.empty}</p>
      ) : (
        <table className="mt-3 w-full text-left text-xs">
          <thead className="text-muted-foreground">
            <tr>
              <th className="py-1 font-medium">{m.columns.device}</th>
              <th className="py-1 font-medium">{m.columns.system}</th>
              <th className="py-1 font-medium">{m.columns.since}</th>
              <th className="py-1 font-medium">{m.columns.link}</th>
              <th className="py-1" />
            </tr>
          </thead>
          <tbody>
            {devices.map((d) => (
              <tr key={d.host_id} className="border-t border-border">
                <td className="py-1.5 font-mono">{d.name}</td>
                <td className="py-1.5">{d.os ? [d.os, d.os_version].filter(Boolean).join(' ') : <span className="text-muted-foreground">{m.unknownSystem}</span>}</td>
                <td className="py-1.5">{fmt.dateTime(d.enrolled_at)}</td>
                <td className="py-1.5">{d.link_name}</td>
                <td className="py-1.5 text-right">
                  <span className="inline-flex gap-2">
                    <Button type="button" variant="primary" disabled={decide.isPending} onClick={() => void act(d.host_id, d.name, true)}>
                      <Check size={13} /> {m.approve}
                    </Button>
                    <Button type="button" disabled={decide.isPending} onClick={() => void act(d.host_id, d.name, false)}>
                      <X size={13} /> {m.reject}
                    </Button>
                  </span>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </section>
  );
}
