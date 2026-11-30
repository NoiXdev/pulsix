import { useDryRunScheduleNow, useRunScheduleNow } from '../../api/hooks/useSchedules.ts';
import type { Schedule } from '../../api/types.ts';
import type { RunStartFact } from '../../ui/run-start.tsx';
import { useT } from '../../i18n/useT.ts';
import { RunStartDialog } from '../runs/start/RunStartDialog.tsx';
import { useOpenStartedRun } from '../runs/start/useOpenStartedRun.ts';

/**
 * ScheduleRunDialog asks before a schedule's Run now starts its template
 * (backlog 2.150): the schedule, its template, the schedule's limit and the
 * names of the extra vars it sets (their values stay in the form); then
 * Cancel, Start as dry run (a manual check-mode run with the schedule's
 * values, not one of its runs) and Start run (one of its runs, as before).
 */
export function ScheduleRunDialog({ org, schedule, templateName, onClose }: { org: string; schedule: Schedule; templateName?: string; onClose: () => void }) {
  const t = useT();
  const s = t.runs.start;
  const runNow = useRunScheduleNow(org);
  const dryRun = useDryRunScheduleNow(org);
  const openRun = useOpenStartedRun(org);

  const facts: RunStartFact[] = [
    { label: s.scheduleLabel, value: schedule.name },
    { label: s.template, value: <span className="font-mono">{templateName ?? schedule.template_id.slice(0, 8)}</span> },
  ];
  if (schedule.limit) facts.push({ label: s.limit, value: <span className="font-mono">{schedule.limit}</span> });
  const vars = Object.keys(schedule.extra_vars ?? {});
  if (vars.length > 0) facts.push({ label: s.extraVars, value: <span className="font-mono">{vars.sort().join(', ')}</span> });

  return (
    <RunStartDialog
      title={s.schedule.title(schedule.name)}
      facts={facts}
      note={
        <>
          <p>{s.dryRun}</p>
          <p>{s.schedule.dryRunNote}</p>
        </>
      }
      onStart={async (mode) => {
        const { jobs } = mode === 'dry' ? await dryRun.mutateAsync(schedule.id) : await runNow.mutateAsync(schedule.id);
        const name = templateName ?? schedule.name;
        await openRun(jobs, mode === 'dry' ? s.dryRunStarted(name) : s.started(name));
      }}
      onClose={onClose}
    />
  );
}
