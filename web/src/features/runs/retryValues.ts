import { ApiError } from '../../api/client.ts';
import type { JobDetail } from '../../api/types.ts';
import type { Format } from '../../i18n/format.ts';
import type { Messages } from '../../i18n/types.ts';
import { serverNow } from '../../lib/serverClock.ts';

/**
 * retryNote says what Retry failed repeats of a run (backlog 2.55): the
 * run's own limit and extra vars while a failed schedule or webhook run
 * keeps them (with until when) and the retry can be started, the
 * template's own values for a schedule or webhook run that kept none or
 * whose time has passed, and nothing (null) for any other run. The values
 * themselves are never served. A disabled Retry failed never reads "kept
 * until" (fix round 1 F1).
 */
export function retryNote(
  job: Pick<JobDetail, 'trigger' | 'overrides_kept_until'>,
  t: Messages,
  fmt: Format,
  retryable: boolean,
  now: number = serverNow(),
): string | null {
  // A kept time in the past means the values are gone (the API keeps the
  // time as a record); it is judged on the server's clock and shown in
  // the person's own zone (fix round 1 F10).
  const until = job.overrides_kept_until;
  if (retryable && until && Date.parse(until) > now) return t.runs.detail.retryKeptNote(fmt.dateTime(until, { dateStyle: 'medium', timeStyle: 'short' }));
  if (job.trigger === 'schedule' || job.trigger === 'webhook') return t.runs.detail.retryNote(job.trigger);
  return null;
}

const KEPT_REFUSAL = /kept for its retry are no longer allowed: (.*?); to run with the template's own values/;

/**
 * keptRefusal turns the server's refusal of a run's kept values (a 422,
 * fix round 1 F6) into the localized message that says what to do; any
 * other error comes back unchanged.
 */
export function keptRefusal(err: unknown, t: Messages): unknown {
  if (!(err instanceof ApiError) || err.status !== 422) return err;
  const m = KEPT_REFUSAL.exec(err.message);
  return m ? new Error(t.runs.start.retry.keptRefused(m[1])) : err;
}
