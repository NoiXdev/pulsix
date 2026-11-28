import type { Format } from '../../i18n/format.ts';
import type { Messages } from '../../i18n/types.ts';
import type { Alert, AlertCloseReason, AlertMuteReason, AlertScope, AlertSeverity } from '../../api/types.ts';
import { parseAssertion } from '../checks/assertionFormat.ts';
import { assertionActualText, failureText, isFailureLabel } from '../checks/syntheticLabels.ts';

/**
 * The pure reading rules behind AlertRow, kept beside it rather than inside
 * it — the same split fleetHost.ts and hostChecks.ts already draw: a file
 * exporting a component may not also export plain functions without
 * breaking fast refresh, and the three-fact rule this milestone's whole GUI
 * section exists to enforce (whether an alert is open, its peak severity,
 * and how its tuple reads right now) is worth a table-driven test of its
 * own rather than only ever exercised through a render.
 */

/** AlertRowAlert is AlertRow's own prop shape: Alert (the wire DTO),
 * flattened to camelCase and with `closedAt`/`ackAt`/`snoozedUntil`/
 * `mutedUntil` normalised to `null` (never `undefined`) so a row built by
 * hand in a test does not have to spell out every optional field the API
 * happens to omit. `severity` is the alert's own current severity — never
 * "ok" (the alerts table's own CHECK) — not a live read of the tuple: a
 * flapping alert can be open at `severity: "warn"` while the tuple itself
 * currently reads ok (design decision 6); nothing on the wire DTO carries
 * that live tuple reading at all; v0.4a's row does not either. */
export interface AlertRowAlert {
  id: string;
  hostId: string;
  /** The host's name, joined in by the server (ListAlerts/GetAlert's own
   * SQL, internal/alerts/store_sql.go) — "which machine is this" is the
   * first question an operator asks of this list, and resolving it from
   * hostId client-side cannot answer that for an arbitrary alert without
   * fetching every page of a paginated hosts list. */
  hostName: string;
  /** Backlog 3.133a: the virtualization cluster the alert is about — a
   * cluster alert, whose hostId and hostName are '', or a node's member
   * alert, which has both. '' on every other alert. */
  clusterId: string;
  clusterName: string;
  scope: AlertScope;
  checkKey: string;
  item: string;
  metric: string;
  /** Backlog 3.77: the probing point a per-vantage alert is about —
   * 'manager' or the agent's host id — and that host's name; '' on every
   * other alert. */
  vantage: string;
  vantageName: string;

  openedAt: string;
  severity: AlertSeverity;
  peakSeverity: AlertSeverity;

  closedAt: string | null;
  closedReason: AlertCloseReason | '';

  ackAt: string | null;
  ackBy: string;
  ackSeverity: AlertSeverity | '';
  ackNote: string;

  snoozedUntil: string | null;
  snoozeUntilChange: boolean;

  wasFlapping: boolean;

  muted: boolean;
  muteReason: AlertMuteReason | '';
  mutedUntil: string | null;

  /** Backlog 3.57: when the client's agent was last seen, set by the server
   * only on an open absent warning (scope host, severity warn). */
  notSeenSince: string | null;

  /** Backlog 3.13b: why the alert fired, as of its opening or latest
   * severity change — '' when the server captured none. */
  detail: string;
}

/** alertToRowAlert flattens one Alert (the wire DTO) into the camelCase
 * shape AlertRow reads, normalising every optional field the server omits
 * with `omitempty` to an explicit empty string / null rather than
 * `undefined` — one shape for "a decision has no value here" instead of two. */
export function alertToRowAlert(a: Alert): AlertRowAlert {
  return {
    id: a.id,
    hostId: a.host_id,
    hostName: a.host_name,
    clusterId: a.cluster_id ?? '',
    clusterName: a.cluster_name ?? '',
    scope: a.scope,
    checkKey: a.check_key ?? '',
    item: a.item ?? '',
    metric: a.metric ?? '',
    vantage: a.vantage ?? '',
    vantageName: a.vantage_name ?? '',
    openedAt: a.opened_at,
    severity: a.severity,
    peakSeverity: a.peak_severity,
    closedAt: a.closed_at ?? null,
    closedReason: a.closed_reason ?? '',
    ackAt: a.ack_at ?? null,
    ackBy: a.ack_by ?? '',
    ackSeverity: a.ack_severity ?? '',
    ackNote: a.ack_note ?? '',
    snoozedUntil: a.snoozed_until ?? null,
    snoozeUntilChange: a.snooze_until_change,
    wasFlapping: a.was_flapping,
    muted: a.muted,
    muteReason: a.mute_reason ?? '',
    mutedUntil: a.muted_until ?? null,
    notSeenSince: a.not_seen_since ?? null,
    detail: a.detail ?? '',
  };
}

/** severityRank orders a severity the same way the server's own
 * rules.StateRank does (internal/rules/states.go): unknown ranks below
 * warn deliberately, so one dying agent cannot read as "better" than a
 * known warn and cannot read as worse than a known crit either. Restated
 * here rather than imported because there is nothing to import from — the
 * SPA has no generated client for internal/rules — but the three literal
 * ranks below must never drift from that switch, the same risk
 * store_sql.go's own raiseAlertSeverityRank comment names for the Go side. */
export function severityRank(s: AlertSeverity | 'ok' | ''): number {
  switch (s) {
    case 'crit':
      return 3;
    case 'warn':
      return 2;
    case 'unknown':
      return 1;
    default:
      return 0;
  }
}

/** isAckCovering reports whether alert's acknowledgement still covers its
 * current severity (design decision 2): a worsening severity voids an
 * acknowledgement, an improvement does not. The comparison is against
 * `severity` (the alert's own current tracked severity), never
 * `peakSeverity` — the peak only ever rises, so comparing against it would
 * make every ack of a still-climbing alert read as voided the instant it
 * was given, which is backwards: Reconcile's own advance() voids an ack by
 * comparing the alert's *new* severity to ackSeverity, not the peak. */
export function isAckCovering(a: AlertRowAlert): boolean {
  if (!a.ackAt || a.ackSeverity === '') return false;
  return severityRank(a.severity) <= severityRank(a.ackSeverity);
}

/** subjectLabel names what one alert is about: a host-scope alert (decision
 * 4, the roll-up) carries no check/item/metric at all — the alerts table's
 * own CHECK forbids it — so it reads as "Host" rather than an empty
 * string; a tuple-scope alert names its check, then its item and metric
 * when they are not empty (a whole-host metric has no item name, v0.3b-3's
 * own "items with an empty name are not rows at all").
 *
 * A host-scope alert with severity warn is the absent warning (backlog
 * 3.57): a client host not seen for days. It says since when, from the
 * server's own `notSeenSince` (set only while it is open); without that it
 * says only "Not seen" — no date is worked out from anything else. */
export function subjectLabel(a: AlertRowAlert, t: Messages, fmt: Format): string {
  if (a.scope === 'host') {
    if (a.severity !== 'warn') return t.alerts.row.subjectHost;
    if (a.notSeenSince) return t.alerts.row.subjectNotSeenSince(fmt.dateTime(a.notSeenSince, { dateStyle: 'medium', timeStyle: 'short' }));
    return t.alerts.row.subjectNotSeen;
  }
  return [a.checkKey, a.item, a.metric, vantageLabel(a, t)].filter((p) => p !== '').join(' · ');
}

/** vantageLabel says where a per-vantage alert was seen from (backlog
 * 3.77): the Pulsix server, or the agent's host — by its id while the host
 * has no name; '' on every other alert. */
export function vantageLabel(a: Pick<AlertRowAlert, 'vantage' | 'vantageName'>, t: Messages): string {
  if (a.vantage === '') return '';
  if (a.vantage === 'manager') return t.alerts.row.fromServer;
  return t.alerts.row.fromVantage(a.vantageName || a.vantage.slice(0, 8));
}

/** closeReasonLabel is the label of a closed alert's reason, '' when it
 * has none. A reason this build has no label for — a newer server's —
 * is shown as it came rather than dropped or rendered as "undefined". */
export function closeReasonLabel(reason: AlertCloseReason | '', t: Messages): string {
  if (reason === '') return '';
  const labels: Partial<Record<string, string>> = t.alerts.closeReason;
  return labels[reason] ?? reason;
}

/** muteLabel explains why an alert is currently muted, and until when — or
 * null when it is not muted at all. A snooze with no `mutedUntil` is the
 * unbounded "until the alert's severity next changes" shape (Snooze's own
 * "never both, never neither"); maintenance and silence windows always
 * carry an end, by construction of the window they come from. */
export function muteLabel(a: AlertRowAlert, t: Messages, fmt: Format): string | null {
  if (!a.muted) return null;
  const reason = a.muteReason === 'silence' ? 'silence' : a.muteReason === 'maintenance' ? 'maintenance' : 'snooze';
  if (!a.mutedUntil) return t.alerts.mute[`${reason}Open` as const];
  return t.alerts.mute[reason](fmt.dateTime(a.mutedUntil, { dateStyle: 'medium', timeStyle: 'short' }));
}

/** The server's separator between a failed assertion's expression and
 * the value it saw (internal/app alerts_detail_ports.go). */
const SAW = ' — saw ';

/**
 * detailText words an alert's (or an alert event's) detail, or returns
 * null when there is none (backlog 3.13b). The server captures one of two
 * shapes: a synthetic check's failure reason — a bare label of the
 * failure vocabulary, translated here — or a failed assertion's
 * "<expression> — saw <actual>" (either part may be missing), whose
 * connecting word is translated and whose `absent`/`(hidden)` are. The
 * expression and the value seen are data: the value comes from the
 * monitored site, so the split takes the first separator after which the
 * part before it is a whole expression, and anything else is shown as it
 * came.
 */
export function detailText(detail: string | null | undefined, t: Messages): string | null {
  if (!detail) return null;
  if (isFailureLabel(t, detail)) return failureText(t, detail);
  if (detail.startsWith('saw ')) return t.alerts.detail.sawOnly(assertionActualText(t, detail.slice('saw '.length)));
  for (let at = detail.indexOf(SAW); at >= 0; at = detail.indexOf(SAW, at + 1)) {
    const expression = detail.slice(0, at);
    if (parseAssertion(`x=${expression}`)) {
      return t.alerts.detail.saw(expression, assertionActualText(t, detail.slice(at + SAW.length)));
    }
  }
  return detail;
}

/** subjectName is the first line of an alert: its host, or for a cluster
 * alert without a host its cluster (backlog 3.133a). */
export function subjectName(a: Pick<AlertRowAlert, 'hostName' | 'clusterName'>, t: Messages): string {
  if (a.hostName !== '') return a.hostName;
  return a.clusterName === '' ? '' : t.alerts.row.cluster(a.clusterName);
}
