import { useState } from 'react';
import { Button } from '../../ui/button.tsx';
import { useConfirm } from '../../ui/confirmContext.ts';
import { useToast } from '../../ui/toastContext.ts';
import { useDiscardPendingTrigger, useTriggerPending } from '../../api/hooks/useTriggers.ts';
import type { Trigger } from '../../api/types.ts';
import { useFormat } from '../../i18n/format.ts';
import { useT } from '../../i18n/useT.ts';
import { PendingRunDialog } from './PendingRunDialog.tsx';

/**
 * PendingRun is a settling trigger's collected run while it waits (backlog
 * 2.137): how many deliveries it holds, when it starts unless more arrive
 * and the latest it starts at. "Run now" asks first (PendingRunDialog,
 * backlog 2.150: start it at once as the person, or dry-run it and leave
 * it waiting; canRun: the test call's permission); "Discard" drops it after asking
 * (canDiscard). Nothing shows while none waits; a settling trigger is
 * asked every ten seconds, so one that starts waiting shows; a trigger
 * without a settle delay is not asked.
 */
export function PendingRun({ org, trigger, canRun, canDiscard }: { org: string; trigger: Trigger; canRun: boolean; canDiscard: boolean }) {
  const t = useT();
  const m = t.triggers.settle;
  const fmt = useFormat();
  const toast = useToast();
  const ask = useConfirm();
  const settling = (trigger.settle_seconds ?? 0) > 0;
  const pending = useTriggerPending(org, trigger.id, settling, settling).data?.pending;
  const discard = useDiscardPendingTrigger(org);
  const [asking, setAsking] = useState(false);
  if (!pending) return null;

  async function onDiscard() {
    if (!(await ask({ message: m.discardConfirm(trigger.name), confirmLabel: m.discard, destructive: true }))) return;
    try {
      await discard.mutateAsync(trigger.id);
      toast.show(m.discarded);
    } catch (err) {
      toast.show(err instanceof Error ? err.message : m.discardFailed, 'destructive');
    }
  }

  return (
    <section aria-label={m.pendingTitle} className="flex flex-col gap-1 rounded-md border border-[var(--px-warn)] px-3 py-2 text-xs">
      <p className="font-semibold">{m.pendingTitle}</p>
      <p>{m.deliveries(pending.deliveries)}</p>
      <p>{m.due(fmt.dateTime(pending.due_at))}</p>
      <p className="text-muted-foreground">{m.deadline(fmt.dateTime(pending.deadline_at))}</p>
      {(canRun || canDiscard) && (
        <div className="mt-1 flex flex-wrap gap-2">
          {canRun && (
            <Button type="button" disabled={asking} onClick={() => setAsking(true)}>
              {m.runNow}
            </Button>
          )}
          {canDiscard && (
            <Button type="button" variant="destructive" disabled={discard.isPending} onClick={() => void onDiscard()}>
              {m.discard}
            </Button>
          )}
        </div>
      )}
      {asking && <PendingRunDialog org={org} trigger={trigger} deliveries={pending.deliveries} onClose={() => setAsking(false)} />}
    </section>
  );
}
