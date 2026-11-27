import { useState } from 'react';
import { Link } from '@tanstack/react-router';
import { useT } from '../../i18n/useT.ts';
import { Button } from '../../ui/button.tsx';
import { Card } from '../../ui/table.tsx';
import { useAlerts } from '../../api/hooks/useAlerts.ts';
import { AlertRow } from './AlertRow.tsx';
import { alertToRowAlert } from './alertRow.ts';
import { AlertTimelinePanel } from './AlertTimelinePanel.tsx';
import { useAlertCommands } from './alertActions.ts';
import { AcknowledgeDialog } from './AcknowledgeDialog.tsx';
import { SnoozeDialog } from './SnoozeDialog.tsx';

export interface HostAlertsCardProps {
  org: string;
  hostId: string;
  /** Backlog 3.133a: set on the cluster page, where the card lists the
   * cluster's open alerts (?cluster=) instead of a host's; hostId is then
   * ''. */
  clusterId?: string;
  /** `checks.read` — the same bar HostChecksCard and the org-wide Alerts
   * page both hold for monitoring data; without it nothing is requested. */
  canRead: boolean;
  /** `alerts.handle` — the same bar the org-wide Alerts page holds for
   * acknowledging and snoozing; without it each row is read-only. */
  canWrite?: boolean;
}

/**
 * HostAlertsCard is the host page's own alerts section (v0.4a design doc,
 * "GUI": "an alerts section on the host page reading the same endpoint
 * filtered"). It reads GET /orgs/{org}/alerts?host={hostId}&state=open —
 * the exact list route the org-wide Alerts page uses, filtered to this
 * host — never a host-specific route: alert_handlers.go's own doc comment
 * is explicit that the host view is a filter on List, not a seventh
 * endpoint, and there is nothing else to call here.
 *
 * `state=open` is deliberate, not an incidental default: a host page
 * answers "what is wrong with this machine right now", and the empty
 * state below — "no alerts, this host is healthy" — is most of this
 * card's value. That state is unreachable if closed alerts stayed in the
 * list: a host that ever had a single alert would show a row forever and
 * could never again read as healthy.
 *
 * The history is not lost, only moved: HostAlertsHistoryLink, which the
 * host page puts beside its Alerts section title, sends
 * `search={{ host: hostId }}` to the org-wide Alerts page — `alertsRoute`
 * validates that search parameter (router.tsx) and `AlertsPage` seeds its
 * own filter from it, so the operator lands pre-scoped to this host,
 * closed episodes included, with their own `resolved`/`stale` labelling,
 * rather than on the unscoped full list (fix round 2: a first version of
 * this link pointed at the org-wide page with no search at all — the
 * review finding that caught it: "it removed the only path to a host's
 * closed-alert history and pointed at a replacement that does not
 * exist").
 *
 * Each alert renders through AlertRow unmodified, so this card cannot
 * drift from the org-wide page's own three-facts rendering (whether the
 * alert is open, its episode's peak severity, how its tuple reads right
 * now) or its tense-aware flapping marker by inventing a second, slightly
 * different presentation of the same row. The row's actions are the
 * Alerts page's own as well (spec 1.2, "open alerts with snooze"):
 * `canWrite` is `alerts.handle`, the same gate AlertsPage uses, and this
 * card owns the same AcknowledgeDialog and SnoozeDialog and the same
 * unacknowledge/unsnooze mutations, so an operator triaging one machine
 * never has to leave its page to silence what they are looking at.
 *
 * That second question is AlertTimeline, fetched from the detail endpoint
 * (useAlert) only once an operator actually opens one alert's disclosure
 * — the same "mount only while asked for" discipline HostChecksCard's own
 * GraphPanel already uses for a metric's series, so a host with several
 * alerts costs one list request until something is actually expanded.
 */
export function HostAlertsCard({ org, hostId, clusterId, canRead, canWrite = false }: HostAlertsCardProps) {
  const t = useT();
  const alerts = useAlerts(org, clusterId ? { cluster: clusterId, state: 'open' } : { host: hostId, state: 'open' }, canRead);
  const texts = clusterId ? t.alerts.clusterCard : t.alerts.hostCard;
  const commands = useAlertCommands(org);
  const [open, setOpen] = useState<string | null>(null);
  const [acking, setAcking] = useState<string | null>(null);
  const [snoozing, setSnoozing] = useState<string | null>(null);

  // One page is the whole of this card's answer: it asks for open alerts
  // on one host, and a host with more than a page of simultaneously open
  // alerts has a problem no list length fixes. The org-wide page's own
  // paged list (and its `?host=` link, below) is where the rest lives.
  const rows = (alerts.data?.pages.flatMap((p) => p.alerts ?? []) ?? []).map(alertToRowAlert);

  return (
    <Card className="p-4">
      {!canRead && <p className="text-xs text-muted-foreground">{t.alerts.noAccess}</p>}
      {canRead && alerts.isError && (
        <p role="alert" className="text-xs text-destructive">
          {alerts.error instanceof Error ? alerts.error.message : texts.readFailed}
        </p>
      )}
      {canRead && !alerts.data && !alerts.isError && <p className="text-xs text-muted-foreground">{t.common.loading}</p>}
      {canRead && alerts.data && rows.length === 0 && (
        <p className="text-xs text-muted-foreground">{texts.none}</p>
      )}
      {canRead && alerts.data && rows.length > 0 && (
        <ul className="flex flex-col gap-3">
          {rows.map((a) => {
            const isOpen = open === a.id;
            return (
              <li key={a.id} className="rounded-md border border-border">
                <AlertRow
                  alert={a}
                  canWrite={canWrite}
                  onAcknowledge={(alert) => setAcking(alert.id)}
                  onUnacknowledge={(alert) => void commands.unacknowledge(alert)}
                  onSnooze={(alert) => setSnoozing(alert.id)}
                  onUnsnooze={(alert) => void commands.unsnooze(alert)}
                />
                <div className="flex justify-end border-t border-border px-4 py-1.5">
                  <Button type="button" variant="ghost" aria-expanded={isOpen} onClick={() => setOpen(isOpen ? null : a.id)}>
                    {isOpen ? t.alerts.hideTimeline : t.alerts.showTimeline}
                  </Button>
                </div>
                {isOpen && (
                  <div className="border-t border-border p-3">
                    <AlertTimelinePanel org={org} alertId={a.id} />
                  </div>
                )}
              </li>
            );
          })}
        </ul>
      )}
      {acking && <AcknowledgeDialog org={org} alertId={acking} onClose={() => setAcking(null)} />}
      {snoozing && <SnoozeDialog org={org} alertId={snoozing} onClose={() => setSnoozing(null)} />}
    </Card>
  );
}

/** HostAlertsHistoryLink is the way from the host's open alerts to all of
 * them, closed ones included: the org-wide Alerts page pre-filtered to the
 * host (see HostAlertsCard). The host page renders it beside the Alerts
 * section's title, which names the card. Nothing without `checks.read`. */
export function HostAlertsHistoryLink({ org, hostId, canRead }: HostAlertsCardProps) {
  const t = useT();
  if (!canRead) return null;
  return (
    <Link to="/o/$org/alerts" params={{ org }} search={{ host: hostId }} className="text-xs text-muted-foreground hover:text-primary">
      {t.alerts.hostCard.fullHistory}
    </Link>
  );
}
