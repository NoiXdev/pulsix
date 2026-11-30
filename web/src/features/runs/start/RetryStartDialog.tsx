import { useDryRunRetryFailed, useRetryEnrollment, useRetryFailedJobs } from '../../../api/hooks/useJobs.ts';
import type { JobDetail } from '../../../api/types.ts';
import type { RunStartFact } from '../../../ui/run-start.tsx';
import { useT } from '../../../i18n/useT.ts';
import { useFormat } from '../../../i18n/format.ts';
import { failedHostCount } from '../status.ts';
import { keptRefusal, retryNote } from '../retryValues.ts';
import { RunStartDialog } from './RunStartDialog.tsx';
import { useOpenStartedRun } from './useOpenStartedRun.ts';

/**
 * RetryStartDialog asks before a run's failed hosts run again (backlog
 * 2.150): the template, how many hosts the retry targets, the hosts it
 * enrols the agent on (read fresh, spec 2026-11-25 B) and, for a schedule's
 * or webhook's run, whether it repeats the run's values (kept for a week,
 * backlog 2.55) or the template's; then Cancel,
 * Start as dry run (check mode on the failed hosts; no follow-ups, no
 * agents) and Start run.
 */
export function RetryStartDialog({ org, job, onClose }: { org: string; job: JobDetail; onClose: () => void }) {
  const t = useT();
  const fmt = useFormat();
  const s = t.runs.start;
  const retry = useRetryFailedJobs(org, job.id);
  const dryRun = useDryRunRetryFailed(org, job.id);
  const preview = useRetryEnrollment(org, job.id, true);
  const openRun = useOpenStartedRun(org);

  const enrolHosts = preview.data?.enrols ? (preview.data.hosts ?? []) : [];
  const facts: RunStartFact[] = [];
  if (job.template) facts.push({ label: s.template, value: <span className="font-mono">{job.template.name}</span> });
  facts.push({ label: s.failedHosts, value: <span className="font-mono">{failedHostCount(job.stats)}</span> });
  if (enrolHosts.length > 0) facts.push({ label: s.enrols, value: <span className="font-mono">{enrolHosts.map((h) => h.name).join(', ')}</span> });
  // The dialog opens only from an enabled Retry failed.
  const values = retryNote(job, t, fmt, true);
  const hasFollowUps = (job.chain?.follow_ups ?? []).length > 0;

  return (
    <RunStartDialog
      title={s.retry.title}
      facts={facts}
      startDisabled={!preview.data}
      note={
        <>
          {values && <p>{values}</p>}
          <p>{s.dryRun}</p>
          {hasFollowUps && <p>{s.dryRunNoFollowUps}</p>}
          {enrolHosts.length > 0 && <p>{s.dryRunNoAgents}</p>}
        </>
      }
      onStart={async (mode) => {
        let jobs;
        try {
          ({ jobs } =
            mode === 'dry'
              ? await dryRun.mutateAsync()
              : await retry.mutateAsync({ enrollHostIds: preview.data?.enrols ? enrolHosts.map((h) => h.id) : undefined }));
        } catch (err) {
          throw keptRefusal(err, t);
        }
        await openRun(jobs, mode === 'dry' ? s.retry.dryRunStarted : s.retry.started);
      }}
      onClose={onClose}
    >
      {preview.isError && (
        <p role="alert" className="text-xs text-destructive">
          {s.previewFailed}
        </p>
      )}
    </RunStartDialog>
  );
}
