import { useDryRunPendingTrigger, useRunPendingTrigger } from '../../api/hooks/useTriggers.ts';
import type { Trigger } from '../../api/types.ts';
import { useToast } from '../../ui/toastContext.ts';
import { useT } from '../../i18n/useT.ts';
import { RunStartDialog } from '../runs/start/RunStartDialog.tsx';
import { useOpenStartedRun } from '../runs/start/useOpenStartedRun.ts';

/**
 * PendingRunDialog asks before a settling trigger's collected run starts
 * now (backlog 2.150): the trigger and how many deliveries it collected
 * (their values are a sender's, sealed, and not shown); then Cancel, Start
 * as dry run (a manual check-mode run with the collected values, which
 * leaves the collected run waiting; not for a repository sync) and Start
 * run (the collected run itself, as before).
 */
export function PendingRunDialog({ org, trigger, deliveries, onClose }: { org: string; trigger: Trigger; deliveries: number; onClose: () => void }) {
  const t = useT();
  const s = t.runs.start;
  const m = t.triggers.settle;
  const toast = useToast();
  const run = useRunPendingTrigger(org);
  const dryRun = useDryRunPendingTrigger(org);
  const openRun = useOpenStartedRun(org);
  const sync = trigger.kind === 'repo_sync';

  return (
    <RunStartDialog
      title={s.trigger.title(trigger.name)}
      facts={[
        { label: s.triggerLabel, value: <span className="font-mono">{trigger.name}</span> },
        { label: s.deliveries, value: <span className="font-mono">{deliveries}</span> },
      ]}
      noDryRun={sync ? s.noDryRun.repoSync : undefined}
      note={
        sync ? undefined : (
          <>
            <p>{s.trigger.values}</p>
            <p>{s.dryRun}</p>
            <p>{s.trigger.dryRunNote}</p>
          </>
        )
      }
      onStart={async (mode) => {
        if (mode === 'dry') {
          const { jobs } = await dryRun.mutateAsync(trigger.id);
          await openRun(jobs, s.dryRunStarted(trigger.name));
          return;
        }
        const res = await run.mutateAsync(trigger.id);
        const outcome = res.outcome === 'failed' || res.outcome === 'disabled' ? res.outcome : 'triggered';
        toast.show(m.started[outcome], outcome === 'triggered' ? undefined : 'warn');
      }}
      onClose={onClose}
    />
  );
}
