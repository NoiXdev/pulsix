import type { Tone } from '../../../ui/badge.tsx';
import type { IncidentImpact, IncidentStatus } from '../../../api/types.ts';

/** Incident statuses in the order an incident usually moves through
 * them, and the impacts an author states (plan 5B). */
export const STATUSES: IncidentStatus[] = ['investigating', 'identified', 'monitoring', 'resolved'];
export const IMPACTS: IncidentImpact[] = ['degraded', 'outage'];

/** impactTone colours an impact the way the public banner does. */
export function impactTone(impact: IncidentImpact): Tone {
  return impact === 'outage' ? 'crit' : 'warn';
}

/** statusTone: resolved reads as done, anything else as still open. */
export function statusTone(status: IncidentStatus): Tone {
  return status === 'resolved' ? 'ok' : 'accent';
}

/** toggle adds id to list or takes it out. */
export function toggle(list: string[], id: string): string[] {
  return list.includes(id) ? list.filter((x) => x !== id) : [...list, id];
}

/** keepOnPages drops the components whose page is not among pageIds (an
 * affected component must be on one of the incident's pages, plan 5B
 * R5). componentPage maps a component to its page; one not known yet is
 * kept until its page's components have loaded. */
export function keepOnPages(componentIds: string[], pageIds: string[], componentPage: Map<string, string>): string[] {
  return componentIds.filter((c) => {
    const page = componentPage.get(c);
    return page === undefined || pageIds.includes(page);
  });
}
