import { describe, expect, it } from 'vitest';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { pickOption } from '../../test/pickOption.ts';
import { renderRoutes } from '../../test/renderRoutes.tsx';
import { NotificationsPage } from './NotificationsPage.tsx';

type Cell = { event: string; kind: string; value: string; effective: boolean; source: string; source_group_id?: string };

const cell = (event: string, value: string, effective: boolean, source: string, extra: Partial<Cell> = {}): Cell => ({
  event,
  kind: 'in_app',
  value,
  effective,
  source,
  ...extra,
});

const DOC = {
  kinds: [
    { kind: 'in_app', available: true, ready: true },
    { kind: 'email', available: false, ready: false },
    { kind: 'push', available: false, ready: false },
  ],
  person: {
    events: ['alert_critical', 'alert_warning', 'run_failed'],
    cells: [cell('alert_critical', 'inherit', true, 'installation'), cell('alert_warning', 'on', true, 'user'), cell('run_failed', 'inherit', false, 'installation')],
  },
  orgs: [
    {
      id: 'org-1',
      slug: 'acme',
      name: 'Acme',
      scope: {
        events: ['alert_critical', 'alert_warning'],
        cells: [cell('alert_critical', 'off', false, 'user_org'), cell('alert_warning', 'inherit', true, 'user')],
      },
      groups: [
        {
          id: 'g-1',
          name: 'web servers',
          priority: 5,
          scope: { events: ['alert_critical'], cells: [cell('alert_critical', 'on', true, 'user_group', { source_group_id: 'g-1' })] },
        },
      ],
    },
  ],
};

/** MAIL_DOC offers the e-mail column (backlog 4.44b); ready says whether
 * the installation's mail is set up. */
const mailDoc = (ready: boolean, emailValue = 'inherit') => ({
  kinds: [
    { kind: 'in_app', available: true, ready: true },
    { kind: 'email', available: true, ready },
    { kind: 'push', available: false, ready: false },
  ],
  person: {
    events: ['alert_critical'],
    cells: [cell('alert_critical', 'inherit', true, 'installation'), cell('alert_critical', emailValue, false, emailValue === 'inherit' ? 'installation' : 'user', { kind: 'email' })],
  },
  orgs: [{ id: 'org-1', slug: 'acme', name: 'Acme', scope: { events: [], cells: [] }, groups: [] }],
});

const MAILS = {
  mails: [
    { id: 'm-1', org_name: 'Acme', event: 'alert_critical', subject: 'Critical: cpu on web-1 · Acme', status: 'sent', created_at: '2026-11-30T10:00:00Z' },
    { id: 'm-2', org_name: 'Acme', event: 'run_failed', subject: 'Run failed: deploy · Acme', status: 'failed', created_at: '2026-11-30T09:00:00Z' },
    { id: 'm-3', org_name: 'Acme', event: 'run_request_waiting', subject: '', status: 'skipped', created_at: '2026-11-30T08:00:00Z' },
    { id: 'm-4', org_name: 'Acme', event: 'alert_critical', subject: 'Critical: disk on db-1 · Acme', status: 'cancelled', created_at: '2026-11-30T07:00:00Z' },
  ],
};

function setup(doc: unknown = DOC) {
  const puts: unknown[] = [];
  mockApi({
    'GET /api/v1/auth/me/notification-mails': MAILS,
    'GET /api/v1/auth/me/notification-settings': doc,
    'PUT /api/v1/auth/me/notification-settings': (req: MockRequest) => {
      puts.push(req.body);
      return doc;
    },
  });
  renderRoutes([{ path: '/notifications', component: NotificationsPage }], '/o/acme/notifications');
  return puts;
}

describe('NotificationsPage', () => {
  it('shows the matrix for all organizations with the value in effect and where it comes from', async () => {
    setup();
    const group = await screen.findByRole('group', { name: 'In app: Alert opened or worse: warning' });
    expect(within(group).getByRole('radio', { name: 'On' })).toBeChecked();
    expect(screen.getByTestId('effective-alert_critical-in_app')).toHaveTextContent('On · default of this installation');
    expect(screen.getByTestId('effective-run_failed-in_app')).toHaveTextContent('Off · default of this installation');
    // Columns this installation does not deliver are not shown.
    expect(screen.queryByText('E-mail')).toBeNull();
  });

  it('saves a cell at once for the scope chosen', async () => {
    const user = userEvent.setup();
    const puts = setup();
    const group = await screen.findByRole('group', { name: 'In app: Run failed' });
    await user.click(within(group).getByRole('radio', { name: 'On' }));
    await waitFor(() => expect(puts).toEqual([{ scope: 'person', event: 'run_failed', kind: 'in_app', value: 'on' }]));

    await pickOption(screen, 'Applies to', 'Acme');
    const crit = await screen.findByRole('group', { name: 'In app: Alert opened or worse: critical' });
    expect(within(crit).getByRole('radio', { name: 'Off' })).toBeChecked();
    expect(screen.getByTestId('effective-alert_critical-in_app')).toHaveTextContent('Off · your setting for this organization');
    await user.click(within(crit).getByRole('radio', { name: 'Inherit' }));
    await waitFor(() => expect(puts).toContainEqual({ scope: 'org', org_id: 'org-1', event: 'alert_critical', kind: 'in_app', value: 'inherit' }));
  });

  it('sets alert rows per monitoring group', async () => {
    const user = userEvent.setup();
    const puts = setup();
    await screen.findByRole('group', { name: 'In app: Run failed' });
    await pickOption(screen, 'Applies to', 'Acme');
    await pickOption(screen, 'Monitoring group', 'web servers');
    expect(await screen.findByTestId('effective-alert_critical-in_app')).toHaveTextContent('On · your setting for group web servers');
    expect(screen.queryByRole('group', { name: 'In app: Alert opened or worse: warning' })).toBeNull();
    const crit = screen.getByRole('group', { name: 'In app: Alert opened or worse: critical' });
    await user.click(within(crit).getByRole('radio', { name: 'Off' }));
    await waitFor(() =>
      expect(puts).toEqual([{ scope: 'group', org_id: 'org-1', group_id: 'g-1', event: 'alert_critical', kind: 'in_app', value: 'off' }]),
    );
  });

  it('says so when the person has no organization', async () => {
    setup({ kinds: DOC.kinds, person: { events: [], cells: [] }, orgs: [] });
    expect(await screen.findByText(/You do not belong to an organization yet/)).toBeInTheDocument();
  });

  it('shows the e-mail column off while e-mail is not set up, and lets the person turn a cell off', async () => {
    const user = userEvent.setup();
    const puts = setup(mailDoc(false, 'on'));
    expect(await screen.findByRole('note')).toHaveTextContent('E-mail is not set up on this installation');
    const group = screen.getByRole('group', { name: 'E-mail: Alert opened or worse: critical' });
    // Only "on" is locked (4.44b fix round 1, F6): off and inherit clean up.
    expect(within(group).getByRole('radio', { name: 'On' })).toBeDisabled();
    expect(within(group).getByRole('radio', { name: 'Inherit' })).toBeEnabled();
    await user.click(within(group).getByRole('radio', { name: 'Off' }));
    await waitFor(() => expect(puts).toEqual([{ scope: 'person', event: 'alert_critical', kind: 'email', value: 'off' }]));
    expect(screen.getByTestId('effective-alert_critical-email')).toHaveTextContent('Off · not set up on this installation');
    expect(screen.getByRole('group', { name: 'In app: Alert opened or worse: critical' })).toBeEnabled();
  });

  it('saves an e-mail cell and lists the recent e-mails with their status', async () => {
    const user = userEvent.setup();
    const puts = setup(mailDoc(true));
    const group = await screen.findByRole('group', { name: 'E-mail: Alert opened or worse: critical' });
    expect(screen.queryByRole('note')).toBeNull();
    await user.click(within(group).getByRole('radio', { name: 'On' }));
    await waitFor(() => expect(puts).toEqual([{ scope: 'person', event: 'alert_critical', kind: 'email', value: 'on' }]));
    const list = await screen.findByRole('list', { name: 'Recent e-mails' });
    const rows = within(list).getAllByRole('listitem');
    expect(rows).toHaveLength(4);
    expect(rows[0]).toHaveTextContent('Critical: cpu on web-1 · Acme');
    expect(rows[0]).toHaveTextContent('Sent');
    expect(rows[1]).toHaveTextContent('Failed');
    // A skipped mail shows a neutral line, never what it was about.
    expect(rows[2]).toHaveTextContent('A notification you can no longer see');
    expect(rows[2]).toHaveTextContent('Not sent');
    expect(rows[3]).toHaveTextContent('Cancelled');
  });

  it('shows the browser column, the browsers card and the recent browser notifications when push is available (backlog 4.44c)', async () => {
    mockApi({
      'GET /api/v1/auth/me/notification-settings': {
        kinds: [
          { kind: 'in_app', available: true, ready: true },
          { kind: 'email', available: false, ready: false },
          { kind: 'push', available: true, ready: true },
        ],
        person: {
          events: ['alert_critical'],
          cells: [cell('alert_critical', 'inherit', true, 'installation'), cell('alert_critical', 'inherit', true, 'installation', { kind: 'push' })],
        },
        orgs: [{ id: 'org-1', slug: 'acme', name: 'Acme', scope: { events: [], cells: [] }, groups: [] }],
      },
      'GET /api/v1/auth/me/push': { enabled: true, public_key: 'AA', unreachable: false, browsers: [] },
      'GET /api/v1/auth/me/notification-pushes': {
        pushes: [
          { id: 'p-1', org_name: 'Acme', event: 'alert_critical', text: 'Critical: cpu on web-1', browser: 'Firefox', system: 'Linux', status: 'sent', created_at: '2026-11-30T10:00:00Z' },
        ],
      },
    });
    renderRoutes([{ path: '/notifications', component: NotificationsPage }], '/o/acme/notifications');
    expect(await screen.findByRole('group', { name: 'Browser: Alert opened or worse: critical' })).toBeInTheDocument();
    expect(await screen.findByText('Browser notifications are not turned on in any browser yet.')).toBeInTheDocument();
    const list = await screen.findByRole('list', { name: 'Recent browser notifications' });
    expect(within(list).getByRole('listitem')).toHaveTextContent('Acme: Critical: cpu on web-1');
    expect(within(list).getByRole('listitem')).toHaveTextContent('Firefox on Linux');
  });
});
