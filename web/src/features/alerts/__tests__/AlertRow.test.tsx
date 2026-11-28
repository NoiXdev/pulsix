import { describe, expect, it, vi } from 'vitest';
import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { en } from '../../../i18n/en/index.ts';
import { de } from '../../../i18n/de/index.ts';
import { formatter } from '../../../i18n/format.ts';
import { AlertRow } from '../AlertRow.tsx';
import { alertToRowAlert, detailText, isAckCovering, muteLabel, severityRank, subjectLabel, type AlertRowAlert } from '../alertRow.ts';
import { I18nProvider } from '../../../i18n/I18nProvider.tsx';
import type { Alert } from '../../../api/types.ts';

const open: AlertRowAlert = {
  id: 'a1',
  hostId: 'h1',
  hostName: 'web-1',
  clusterId: '',
  clusterName: '',
  scope: 'tuple',
  checkKey: 'disk',
  item: '/var',
  metric: 'use_pct',
  vantage: '',
  vantageName: '',
  openedAt: '2026-10-01T00:00:00Z',
  severity: 'warn',
  peakSeverity: 'warn',
  closedAt: null,
  closedReason: '',
  ackAt: null,
  ackBy: '',
  ackSeverity: '',
  ackNote: '',
  snoozedUntil: null,
  snoozeUntilChange: false,
  wasFlapping: false,
  muted: false,
  muteReason: '',
  mutedUntil: null,
  notSeenSince: null,
  detail: '',
};

describe('AlertRow', () => {
  it('shows open-ness, peak severity and the current tuple state as three facts', () => {
    render(<AlertRow alert={{ ...open, peakSeverity: 'crit', severity: 'warn' }} />);
    expect(screen.getByTestId('alert-open')).toBeInTheDocument();
    expect(screen.getByTestId('alert-peak')).toHaveTextContent(/crit/i);
    expect(screen.getByTestId('alert-current')).toHaveTextContent(/warn/i);
  });

  it('names the alert\'s own host, not its raw id, as the first thing an operator reads', () => {
    // "Which machine is this" is the front door's own first question
    // (review finding after the first draft shipped only a truncated
    // host_id) — the id stays available (the title attribute) but must
    // not be the visible text a bare render shows.
    render(<AlertRow alert={{ ...open, hostId: 'c0ffee00-0000-0000-0000-000000000000', hostName: 'db-primary' }} />);
    const hostCell = screen.getByTestId('alert-host');
    expect(hostCell).toHaveTextContent('db-primary');
    expect(hostCell).not.toHaveTextContent('c0ffee00');
  });

  it('names a cluster alert after its cluster, which has no host (backlog 3.133a)', () => {
    render(<AlertRow alert={{ ...open, hostId: '', hostName: '', clusterId: 'c1', clusterName: 'lab', checkKey: 'proxmox', item: 'cluster', metric: 'pve.quorate' }} />);
    expect(screen.getByTestId('alert-host')).toHaveTextContent('Cluster lab');
  });

  it('maps cluster_id and cluster_name off the wire', () => {
    const wire: Alert = {
      id: 'a1', host_id: '', host_name: '', scope: 'tuple', opened_at: '2026-10-01T00:00:00Z',
      severity: 'crit', peak_severity: 'crit', snooze_until_change: false, was_flapping: false, muted: false,
    };
    const row = alertToRowAlert({ ...wire, cluster_id: 'c1', cluster_name: 'lab' });
    expect(row.clusterId).toBe('c1');
    expect(row.clusterName).toBe('lab');
    expect(alertToRowAlert(wire).clusterName).toBe('');
  });

  it('reads "Open" for an alert whose tuple currently reads ok but which decision 6 keeps open (still flapping)', () => {
    // The row this bug would actually hide: closedAt is still null (the
    // alert never closed, exactly what a flapping tuple does per decision
    // 6), so "open" must say Open regardless of wasFlapping. A row that
    // inferred openness from wasFlapping or from severity instead of
    // closedAt would flip this.
    render(<AlertRow alert={{ ...open, wasFlapping: true }} />);
    expect(screen.getByTestId('alert-open')).toHaveTextContent(/open/i);
  });

  it('shows a flapping marker, so "open while the peak has not been read in a while" has a visible reason (decision 6)', () => {
    // Review finding (Important): wasFlapping was mapped into the row
    // model and never rendered anywhere. The scenario the three-facts
    // rule exists for — Open / peak crit / current warn, because the
    // tuple is still flapping between ok and warn — left the operator
    // with no explanation for why it had not closed. A row that dropped
    // wasFlapping on the floor (or rendered it only in a tooltip no
    // assertion can see) would pass every other test in this file and
    // still fail this one.
    render(<AlertRow alert={{ ...open, wasFlapping: true, severity: 'warn', peakSeverity: 'crit' }} />);
    const marker = screen.getByTestId('alert-flapping');
    expect(marker).toBeInTheDocument();
    // Present tense while the alert is open — "flapped" (the closed row's
    // own past-tense wording, asserted below) would be just as wrong here
    // as the reverse.
    expect(marker).toHaveTextContent(/flapping/i);
  });

  it('shows no flapping marker when the tuple has never flapped', () => {
    render(<AlertRow alert={{ ...open, wasFlapping: false }} />);
    expect(screen.queryByTestId('alert-flapping')).not.toBeInTheDocument();
  });

  it('keeps the flapping marker on a closed, resolved episode, but as a past-tense historical note', () => {
    // Review finding (Important), round 2: wasFlapping only ever latches
    // and never clears (store_sql.go's own SetAlertFlapping), so a closed
    // episode that flapped while it was open still carries the flag —
    // rightly so, "this episode flapped" is real history worth keeping
    // visible. What is NOT right is reusing the open row's present-tense
    // copy ("is still flapping", "keeps the alert open") beside a Closed
    // pill: that asserts an active problem on an alert that has already
    // resolved. Both new tests use closed fixtures, which is exactly the
    // combination the first draft shipped with no coverage at all.
    render(<AlertRow alert={{ ...open, closedAt: '2026-10-02T00:00:00Z', closedReason: 'resolved', wasFlapping: true }} />);
    expect(screen.getByTestId('alert-open')).toHaveTextContent(/closed/i);
    const marker = screen.getByTestId('alert-flapping');
    expect(marker).toBeInTheDocument();
    expect(marker).toHaveTextContent(/flapped/i);
    expect(marker).not.toHaveTextContent(/is still flapping/i);
  });

  it('never claims a closed alert is still open because of its flapping marker', () => {
    // The title/tooltip is the one place the old copy's "keeps the alert
    // open" language could survive even after the visible label changed —
    // this pins the whole string, not just the visible text.
    render(<AlertRow alert={{ ...open, closedAt: '2026-10-02T00:00:00Z', closedReason: 'resolved', wasFlapping: true }} />);
    const marker = screen.getByTestId('alert-flapping');
    expect(marker.title.toLowerCase()).not.toContain('keeps the alert open');
    expect(marker.title.toLowerCase()).not.toContain('is still flapping');
  });

  it('names a forgotten alert\'s reason on its closed pill', () => {
    render(<AlertRow alert={{ ...open, closedAt: '2026-10-02T00:00:00Z', closedReason: 'forgotten' }} />);
    expect(screen.getByTestId('alert-open')).toHaveTextContent(/closed · forgotten/i);
  });

  it('shows a close reason it has no label for as it came, rather than dropping it', () => {
    // A newer server may close with a reason this build does not know yet;
    // the raw reason is better than a bare "Closed" or "Closed · undefined".
    const unknownReason = 'superseded' as AlertRowAlert['closedReason'];
    render(<AlertRow alert={{ ...open, closedAt: '2026-10-02T00:00:00Z', closedReason: unknownReason }} />);
    expect(screen.getByTestId('alert-open')).toHaveTextContent(/^closed · superseded$/i);
  });

  it('reads "Closed" once closedAt is set, never "Open"', () => {
    render(<AlertRow alert={{ ...open, closedAt: '2026-10-02T00:00:00Z', closedReason: 'resolved' }} />);
    const openCell = screen.getByTestId('alert-open');
    expect(openCell).toHaveTextContent(/closed/i);
    expect(openCell).not.toHaveTextContent(/^open$/i);
  });

  it('renders an acknowledged alert whose severity has since risen as unacknowledged, with a note that the ack was overtaken', () => {
    // Acknowledged at warn, risen to crit since (design decision 2): the
    // ack must no longer read as covering. A component that only checked
    // `ackAt !== null` (ignoring ackSeverity entirely) would still show
    // "Acknowledged" here and never fail — this is exactly the bug this
    // test must catch.
    render(<AlertRow alert={{ ...open, ackAt: '2026-10-01T01:00:00Z', ackSeverity: 'warn', ackBy: 'u1', severity: 'crit', peakSeverity: 'crit' }} />);
    const ack = screen.getByTestId('alert-ack');
    expect(ack).toHaveTextContent(/unacknowledged/i);
    expect(ack).toHaveTextContent(/overtaken/i);
  });

  it('keeps an acknowledgement covering once the alert improves (crit ack holds through a drop to warn)', () => {
    // The other direction decision 2 names explicitly: acknowledged at
    // crit, the tuple settles to warn — still covered. A row that voided
    // any ack whose stored severity differs from the current one (instead
    // of only a *worsening* one) would wrongly read this as unacknowledged.
    render(<AlertRow alert={{ ...open, ackAt: '2026-10-01T01:00:00Z', ackSeverity: 'crit', ackBy: 'u1', severity: 'warn', peakSeverity: 'crit' }} />);
    const ack = screen.getByTestId('alert-ack');
    expect(ack).toHaveTextContent(/acknowledged/i);
    expect(ack).not.toHaveTextContent(/overtaken/i);
  });

  it('shows a fresh ack as covering even on an alert whose peak once reached crit (compares against current severity, not peak)', () => {
    // Acknowledged just now, at warn — the current severity — while the
    // episode's own peak already reached crit earlier and, by decision 1,
    // never comes back down. A row that compared the current severity
    // against peakSeverity instead of ackSeverity, or ackSeverity against
    // peakSeverity instead of severity, would see crit outranking warn and
    // wrongly render this brand-new acknowledgement as already overtaken.
    render(<AlertRow alert={{ ...open, ackAt: '2026-10-01T01:00:00Z', ackSeverity: 'warn', ackBy: 'u1', severity: 'warn', peakSeverity: 'crit' }} />);
    const ack = screen.getByTestId('alert-ack');
    expect(ack).toHaveTextContent(/acknowledged/i);
    expect(ack).not.toHaveTextContent(/overtaken/i);
  });

  it('shows an unacknowledged alert plainly, with no overtaken note', () => {
    render(<AlertRow alert={open} />);
    const ack = screen.getByTestId('alert-ack');
    expect(ack).toHaveTextContent(/unacknowledged/i);
    expect(ack).not.toHaveTextContent(/overtaken/i);
  });

  it('shows a muted alert’s reason and end', () => {
    render(<AlertRow alert={{ ...open, muted: true, muteReason: 'maintenance', mutedUntil: '2026-10-08T12:00:00Z' }} />);
    const mute = screen.getByTestId('alert-mute');
    expect(mute).toHaveTextContent(/maintenance/i);
    // The formatted end date must actually be on screen, not just the word
    // "maintenance" — a component that rendered the reason and silently
    // dropped mutedUntil would still pass a looser assertion.
    expect(mute).toHaveTextContent(/2026|Oct/);
  });

  it('shows an unbounded snooze (until the severity changes) with no end date', () => {
    render(<AlertRow alert={{ ...open, muted: true, muteReason: 'snooze', mutedUntil: null, snoozeUntilChange: true }} />);
    const mute = screen.getByTestId('alert-mute');
    expect(mute).toHaveTextContent(/snooze/i);
    expect(mute).toHaveTextContent(/state changes/i);
  });

  it('renders nothing for alert-mute when the alert is not muted', () => {
    render(<AlertRow alert={open} />);
    expect(screen.queryByTestId('alert-mute')).not.toBeInTheDocument();
  });

  it('offers Acknowledge and Snooze on an open alert when the caller can write', async () => {
    const user = userEvent.setup();
    const onAcknowledge = vi.fn();
    const onSnooze = vi.fn();
    render(<AlertRow alert={open} canWrite onAcknowledge={onAcknowledge} onSnooze={onSnooze} />);

    await user.click(screen.getByRole('button', { name: /acknowledge/i }));
    expect(onAcknowledge).toHaveBeenCalledWith(open);

    await user.click(screen.getByRole('button', { name: /snooze/i }));
    expect(onSnooze).toHaveBeenCalledWith(open);
  });

  it('offers no row actions without write access', () => {
    render(<AlertRow alert={open} canWrite={false} onAcknowledge={vi.fn()} onSnooze={vi.fn()} />);
    expect(screen.queryByRole('button', { name: /acknowledge/i })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /snooze/i })).not.toBeInTheDocument();
  });

  it('offers no acknowledge/snooze actions on a closed alert', () => {
    render(<AlertRow alert={{ ...open, closedAt: '2026-10-02T00:00:00Z', closedReason: 'resolved' }} canWrite />);
    expect(screen.queryByRole('button', { name: /^acknowledge$/i })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /^snooze$/i })).not.toBeInTheDocument();
  });

  it('offers Unacknowledge instead of Acknowledge once the ack covers the current severity', async () => {
    const user = userEvent.setup();
    const onUnacknowledge = vi.fn();
    const covered = { ...open, ackAt: '2026-10-01T01:00:00Z', ackSeverity: 'warn' as const, ackBy: 'u1' };
    render(<AlertRow alert={covered} canWrite onUnacknowledge={onUnacknowledge} />);

    expect(screen.queryByRole('button', { name: /^acknowledge$/i })).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: /unacknowledge/i }));
    expect(onUnacknowledge).toHaveBeenCalledWith(covered);
  });
});

describe('alertRow pure helpers', () => {
  it('alertToRowAlert flattens the wire DTO to camelCase and normalises omitted fields', () => {
    const dto: Alert = {
      id: 'a1',
      host_id: 'h1',
      host_name: 'web-1',
      scope: 'tuple',
      check_key: 'disk',
      item: '/var',
      metric: 'use_pct',
      opened_at: '2026-10-01T00:00:00Z',
      severity: 'warn',
      peak_severity: 'crit',
      snooze_until_change: false,
      was_flapping: false,
      muted: false,
    };
    const row = alertToRowAlert(dto);
    expect(row).toMatchObject({
      id: 'a1',
      hostId: 'h1',
      hostName: 'web-1',
      checkKey: 'disk',
      peakSeverity: 'crit',
      severity: 'warn',
      closedAt: null,
      ackAt: null,
      ackSeverity: '',
      snoozedUntil: null,
      muted: false,
      muteReason: '',
      mutedUntil: null,
    });
  });

  it('severityRank orders unknown below warn and warn below crit, the same order rules.StateRank uses', () => {
    expect(severityRank('unknown')).toBeLessThan(severityRank('warn'));
    expect(severityRank('warn')).toBeLessThan(severityRank('crit'));
    expect(severityRank('ok')).toBeLessThan(severityRank('unknown'));
  });

  it('isAckCovering is false with no acknowledgement at all', () => {
    expect(isAckCovering(open)).toBe(false);
  });

  it('isAckCovering holds through an improvement from crit back to warn (decision 2, "the other direction")', () => {
    const a = { ...open, ackAt: 't', ackSeverity: 'crit' as const, severity: 'warn' as const, peakSeverity: 'crit' as const };
    expect(isAckCovering(a)).toBe(true);
  });

  it('isAckCovering is voided once current severity outranks the stored ack severity', () => {
    const a = { ...open, ackAt: 't', ackSeverity: 'warn' as const, severity: 'crit' as const, peakSeverity: 'crit' as const };
    expect(isAckCovering(a)).toBe(false);
  });

  it('isAckCovering compares against the current severity, not the peak', () => {
    // Acknowledged at warn while the alert's own current severity is also
    // warn (the server stamps ackSeverity from the CURRENT severity at the
    // instant of the ack, never the peak) — but the episode's peak already
    // reached crit earlier and a peak only ever rises, so it stays crit
    // forever after. A version that compared against peakSeverity instead
    // of severity would see rank(crit) > rank(warn) and wrongly report
    // this freshly-covering ack as voided — unlike the two cases above
    // (where peak and ackSeverity happen to be equal, so either field
    // gives the same answer), this is the one case that actually tells the
    // two comparisons apart.
    const a = { ...open, ackAt: 't', ackSeverity: 'warn' as const, severity: 'warn' as const, peakSeverity: 'crit' as const };
    expect(isAckCovering(a)).toBe(true);
  });

  it('subjectLabel names a host-scope alert "Host", carrying no check/item/metric', () => {
    expect(subjectLabel({ ...open, scope: 'host', severity: 'unknown', checkKey: '', item: '', metric: '' }, en, formatter('en'))).toBe('Host');
  });

  it('subjectLabel joins check, item and metric for a tuple-scope alert', () => {
    expect(subjectLabel(open, en, formatter('en'))).toBe('disk · /var · use_pct');
  });

  it('subjectLabel skips an empty item (a whole-host metric)', () => {
    expect(subjectLabel({ ...open, item: '' }, en, formatter('en'))).toBe('disk · use_pct');
  });

  // Backlog 3.77: a per-vantage alert says where it was seen from.
  it('subjectLabel names the probing point of a per-vantage alert', () => {
    const web = { ...open, checkKey: 'web', item: '', metric: 'http.response_ms' };
    expect(subjectLabel({ ...web, vantage: 'manager' }, en, formatter('en'))).toBe('web · http.response_ms · from the Pulsix server');
    expect(subjectLabel({ ...web, vantage: '0198f0a2-0000-7000-8000-000000000001', vantageName: 'probe-fra' }, en, formatter('en'))).toBe(
      'web · http.response_ms · from probe-fra',
    );
    expect(subjectLabel({ ...web, vantage: '0198f0a2-0000-7000-8000-000000000001' }, de, formatter('de'))).toBe('web · http.response_ms · von 0198f0a2');
  });

  it('alertToRowAlert carries the vantage and its name', () => {
    const wire: Alert = {
      id: 'a1', host_id: 'h1', host_name: 'web-1', scope: 'tuple', opened_at: '2026-10-01T00:00:00Z',
      severity: 'warn', peak_severity: 'warn', snooze_until_change: false, was_flapping: false, muted: false,
    };
    const row = alertToRowAlert({ ...wire, vantage: 'h2', vantage_name: 'probe-fra' });
    expect([row.vantage, row.vantageName]).toEqual(['h2', 'probe-fra']);
    expect([alertToRowAlert(wire).vantage, alertToRowAlert(wire).vantageName]).toEqual(['', '']);
  });

  // Backlog 3.57: a host-scope alert with severity warn is the absent
  // warning — a client not seen for days — not the unknown host alert. It
  // says since when, from the server's own not_seen_since; a closed one (or
  // one without the field) says only that it was not seen, never a date
  // worked out from anything else.
  describe('the absent warning', () => {
    const absent: AlertRowAlert = { ...open, scope: 'host', severity: 'warn', peakSeverity: 'warn', checkKey: '', item: '', metric: '', notSeenSince: '2026-10-29T06:42:00Z' };
    const when = (locale: 'en' | 'de') => formatter(locale).dateTime('2026-10-29T06:42:00Z', { dateStyle: 'medium', timeStyle: 'short' });

    it('reads "Not seen since <time>" while open', () => {
      expect(subjectLabel(absent, en, formatter('en'))).toBe(`Not seen since ${when('en')}`);
      expect(subjectLabel(absent, de, formatter('de'))).toBe(`Seit ${when('de')} nicht gesehen`);
    });

    it('reads "Not seen" without a time', () => {
      const closed = { ...absent, closedAt: '2026-11-01T00:00:00Z', closedReason: 'resolved' as const, notSeenSince: null };
      expect(subjectLabel(closed, en, formatter('en'))).toBe('Not seen');
      expect(subjectLabel(closed, de, formatter('de'))).toBe('Nicht gesehen');
    });

    it('leaves the unknown host alert as "Host"', () => {
      expect(subjectLabel({ ...absent, severity: 'unknown', peakSeverity: 'unknown', notSeenSince: null }, en, formatter('en'))).toBe('Host');
    });

    it('is what the row shows under the host name', () => {
      render(<AlertRow alert={absent} />);
      expect(screen.getByTestId('alert-host')).toHaveTextContent(`Not seen since ${when('en')}`);
    });

    it('alertToRowAlert carries not_seen_since, and null when it is absent', () => {
      const dto: Alert = {
        id: 'a1', host_id: 'h1', host_name: 'laptop-1', scope: 'host', opened_at: '2026-11-12T00:00:00Z', severity: 'warn', peak_severity: 'warn',
        snooze_until_change: false, was_flapping: false, muted: false, not_seen_since: '2026-10-29T06:42:00Z',
      };
      expect(alertToRowAlert(dto).notSeenSince).toBe('2026-10-29T06:42:00Z');
      expect(alertToRowAlert({ ...dto, not_seen_since: undefined }).notSeenSince).toBeNull();
    });
  });

  it('muteLabel is null when the alert is not muted', () => {
    expect(muteLabel(open, en, formatter('en'))).toBeNull();
  });

  it('muteLabel names an unbounded snooze as "until the state changes"', () => {
    expect(muteLabel({ ...open, muted: true, muteReason: 'snooze', mutedUntil: null }, en, formatter('en'))).toMatch(/state changes/i);
  });
});

describe('why an alert fired (backlog 3.13b)', () => {
  const http: AlertRowAlert = { ...open, checkKey: 'web', item: 'ok', metric: 'http.assertion', severity: 'crit', peakSeverity: 'crit' };

  it('shows the detail under the subject', () => {
    render(<AlertRow alert={{ ...http, detail: 'status in 200..299 — saw 503' }} />);
    const cell = screen.getByTestId('alert-host');
    expect(cell).toHaveTextContent('web · ok · http.assertion');
    expect(within(cell).getByTestId('alert-detail')).toHaveTextContent('status in 200..299 — saw 503');
  });

  it('shows nothing without a detail', () => {
    render(<AlertRow alert={http} />);
    expect(screen.queryByTestId('alert-detail')).not.toBeInTheDocument();
  });

  it('words a failure reason and the value seen in German', () => {
    render(
      <I18nProvider locale="de">
        <AlertRow alert={{ ...open, checkKey: 'site', item: '', metric: 'tcp.up', detail: 'refused' }} />
        <AlertRow alert={{ ...http, id: 'a2', detail: 'header("X-Id") exists — saw absent' }} />
      </I18nProvider>,
    );
    expect(screen.getAllByTestId('alert-detail').map((d) => d.textContent)).toEqual([
      'Verbindung abgelehnt',
      'header("X-Id") exists – gesehen: nicht vorhanden',
    ]);
  });

  it.each([
    ['timeout', 'timed out'],
    ['status == 200 — saw 503', 'status == 200 — saw 503'],
    ['saw (hidden)', 'saw (hidden)'],
    ['status == 200', 'status == 200'],
    // The value seen comes from the site and may hold the separator.
    ['body contains "a — saw b" — saw "x — saw y"', 'body contains "a — saw b" — saw "x — saw y"'],
    ['something else', 'something else'],
  ])('detailText words %j', (detail, want) => {
    expect(detailText(detail, en)).toBe(want);
  });

  it('detailText finds the expression even where the value seen holds the separator', () => {
    expect(detailText('body contains "a — saw b" — saw absent', de)).toBe('body contains "a — saw b" – gesehen: nicht vorhanden');
    expect(detailText('', en)).toBeNull();
    expect(detailText(undefined, en)).toBeNull();
  });

  it('alertToRowAlert carries detail, and an empty string when it is absent', () => {
    const dto: Alert = {
      id: 'a1', host_id: 'h1', host_name: 'web-1', scope: 'tuple', check_key: 'web', item: '', metric: 'http.up', opened_at: '2026-11-12T00:00:00Z',
      severity: 'crit', peak_severity: 'crit', snooze_until_change: false, was_flapping: false, muted: false, detail: 'timeout',
    };
    expect(alertToRowAlert(dto).detail).toBe('timeout');
    expect(alertToRowAlert({ ...dto, detail: undefined }).detail).toBe('');
  });
});

