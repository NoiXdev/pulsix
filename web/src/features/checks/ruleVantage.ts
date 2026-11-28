import type { Messages } from '../../i18n/types.ts';
import type { Rule, RuleInput } from '../../api/types.ts';

/**
 * A rule on single probing points (backlog 3.77): a per-vantage rule judges
 * each probing point of a synthetic check on its own — every one, the
 * Pulsix server's, or one agent's — and never the check's combined result.
 */

/** VantageMode is how the dialog asks which probing point a per-vantage
 * rule judges; an agent is then chosen by its host. */
export type VantageMode = 'all' | 'manager' | 'agent';

export const VANTAGE_MANAGER = 'manager';

/** vantageModeOf reads a stored vantage back into the dialog's choice. */
export function vantageModeOf(vantage: string | undefined): VantageMode {
  if (!vantage) return 'all';
  return vantage === VANTAGE_MANAGER ? 'manager' : 'agent';
}

/** vantageBody is the per-vantage part of a rule's write body: nothing for
 * a rule on the combined result, per_vantage with the vantage it names
 * otherwise. An agent not chosen yet names none, which the server reads as
 * every probing point — the dialog's own required picker keeps that from
 * being saved. */
export function vantageBody(perVantage: boolean, mode: VantageMode, agentHostId: string): Pick<RuleInput, 'per_vantage' | 'vantage'> {
  if (!perVantage) return {};
  if (mode === 'manager') return { per_vantage: true, vantage: VANTAGE_MANAGER };
  if (mode === 'agent' && agentHostId) return { per_vantage: true, vantage: agentHostId };
  return { per_vantage: true };
}

/** ruleVantageText says, in the rules list, which probing points a
 * per-vantage rule judges; '' for a rule on the combined result. */
export function ruleVantageText(rule: Pick<Rule, 'per_vantage' | 'vantage' | 'vantage_name'>, t: Messages): string {
  if (!rule.per_vantage) return '';
  if (!rule.vantage) return t.checks.ruleVantage.every;
  if (rule.vantage === VANTAGE_MANAGER) return t.checks.ruleVantage.server;
  return t.checks.ruleVantage.agent(rule.vantage_name || rule.vantage.slice(0, 8));
}
