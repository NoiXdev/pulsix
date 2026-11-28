import type { Agent } from '../../api/types.ts';

type CheckLoss = NonNullable<Agent['last_check_loss']>;

/** How long the Checks tab names the agent's latest loss of check results
 * (backlog 3.27) after its newest dropped sample: long enough to explain a
 * gap an operator scrolls back to, short enough that one outage does not
 * stand above the host's checks for ever. The agent card keeps the totals. */
export const LOSS_SHOWN_DAYS = 30;

/** recentCheckLoss is the loss worth naming beside the readings, or null:
 * none reported, or its newest dropped sample older than LOSS_SHOWN_DAYS. */
export function recentCheckLoss(loss: CheckLoss | undefined, now: Date): CheckLoss | null {
  if (!loss) return null;
  const age = now.getTime() - new Date(loss.newest).getTime();
  return age > LOSS_SHOWN_DAYS * 86_400_000 ? null : loss;
}
