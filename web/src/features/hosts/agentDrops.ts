import type { Agent } from '../../api/types.ts';

type CheckLoss = NonNullable<Agent['last_check_loss']>;

/** How long the Checks tab names the agent's latest loss of check results
 * (backlog 3.27) after its newest dropped sample: long enough to explain a
 * gap an operator scrolls back to, short enough that one outage does not
 * stand above the host's checks for ever. The agent card keeps the totals. */
export const LOSS_SHOWN_DAYS = 30;

/** How far ahead of this browser's clock a loss may be dated and still be
 * named: room for a browser clock behind the manager's. Beyond it the date
 * is the agent's clock, and the note would never age out. */
const LOSS_AHEAD_TOLERANCE_MS = 3_600_000;

/** recentCheckLoss is the loss worth naming beside the readings, or null:
 * none reported, its newest dropped sample older than LOSS_SHOWN_DAYS, or
 * dated implausibly far ahead. */
export function recentCheckLoss(loss: CheckLoss | undefined, now: Date): CheckLoss | null {
  if (!loss) return null;
  const age = now.getTime() - new Date(loss.newest).getTime();
  if (age < -LOSS_AHEAD_TOLERANCE_MS) return null;
  return age > LOSS_SHOWN_DAYS * 86_400_000 ? null : loss;
}
