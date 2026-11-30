import type { InboxItem } from '../../api/hooks/usePersonalNotifications.ts';
import type { Messages } from '../../i18n/types.ts';

type Inbox = Messages['inbox'];

/** checkName is an alert's check with its item ("disk /var"), "" for the
 * host roll-up. */
function checkName(s: InboxItem['subject']): string {
  if (!s.check) return '';
  return s.item ? `${s.check} ${s.item}` : s.check;
}

/** itemText is a notification's line: a summary counts, a single item
 * names its host and check, request kind and template, device count or
 * template — never more than the server stored (backlog 4.44a, R18). */
export function itemText(t: Inbox, item: Pick<InboxItem, 'event' | 'summary' | 'count' | 'subject'>): string {
  const s = item.subject;
  // A device notice counts devices, never notices: it is not folded into
  // summaries, as each already batches up to 15 minutes (4.44a F3).
  if (item.event === 'device_waiting') return t.item.devices(s.devices ?? 1);
  if (item.summary) return t.item.summary[item.event](item.count);
  const host = s.host ?? '';
  switch (item.event) {
    case 'alert_critical':
      return t.item.alertCritical(host, checkName(s));
    case 'alert_warning':
      return t.item.alertWarning(host, checkName(s));
    case 'alert_unknown':
      return t.item.alertUnknown(host, checkName(s));
    case 'alert_resolved':
      return t.item.alertResolved(host, checkName(s));
    case 'run_request_waiting':
      return t.item.runRequest(t.item.requestKinds[s.request_kind ?? ''] ?? t.item.requestKinds.other, s.template ?? '');
    case 'run_failed':
      return t.item.runFailed(s.template ?? '');
  }
}

/** itemHref is where a notification opens: its link under the
 * organization's pages. A link that would leave them is not followed. */
export function itemHref(org: string, link: string): string {
  const base = `/o/${encodeURIComponent(org)}`;
  if (!link || link.startsWith('/') || link.includes('://') || link.startsWith('..')) return `${base}/hosts`;
  return `${base}/${link}`;
}
