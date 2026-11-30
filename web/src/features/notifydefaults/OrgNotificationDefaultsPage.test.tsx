import { describe, expect, it } from 'vitest';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient } from '@tanstack/react-query';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { renderRoutes } from '../../test/renderRoutes.tsx';
import { OrgNotificationDefaultsPage } from './OrgNotificationDefaultsPage.tsx';

const cell = (event: string, value: string, effective: boolean, source: string, kind = 'in_app') => ({ event, kind, value, effective, source });

const KINDS_IN_APP = [
  { kind: 'in_app', available: true },
  { kind: 'email', available: false },
  { kind: 'push', available: false },
];

const DOC = {
  kinds: KINDS_IN_APP,
  events: ['run_request_waiting', 'alert_critical', 'run_failed'],
  cells: [
    cell('run_request_waiting', 'inherit', true, 'installation'),
    cell('alert_critical', 'off', false, 'org'),
    cell('run_failed', 'inherit', false, 'installation'),
  ],
};

const org = (role: string) => ({ org: { id: 'o1', name: 'Acme', slug: 'acme', role, created_at: '2026-01-01T00:00:00Z' } });

function setup(role: string, doc: unknown = DOC, locale?: 'de') {
  const puts: unknown[] = [];
  mockApi({
    'GET /api/v1/orgs/acme': org(role),
    'GET /api/v1/orgs/acme/settings/notification-defaults': doc,
    'PUT /api/v1/orgs/acme/settings/notification-defaults': (req: MockRequest) => {
      puts.push(req.body);
      return doc;
    },
  });
  renderRoutes(
    [{ path: '/settings/notification-defaults', component: OrgNotificationDefaultsPage }],
    '/o/acme/settings/notification-defaults',
    new QueryClient({ defaultOptions: { queries: { retry: false } } }),
    locale,
  );
  return puts;
}

describe('OrgNotificationDefaultsPage', () => {
  it('shows each default and what it resolves to', async () => {
    setup('admin');
    const crit = await screen.findByRole('group', { name: 'In app: Alert opened or worse: critical' });
    expect(within(crit).getByRole('radio', { name: 'Off' })).toBeChecked();
    expect(screen.getByTestId('resolves-alert_critical-in_app')).toHaveTextContent('Off · set by this organization');
    expect(screen.getByTestId('resolves-run_request_waiting-in_app')).toHaveTextContent('On · default of this installation');
    expect(screen.getByText(/every member can change every setting/)).toBeInTheDocument();
    // Columns this installation does not deliver are not shown.
    expect(screen.queryByText('E-mail')).toBeNull();
    expect(screen.queryByText('Browser')).toBeNull();
    expect(screen.queryByText(/sends mail to every member/)).toBeNull();
  });

  it('saves a cell at once, inherit included', async () => {
    const user = userEvent.setup();
    const puts = setup('admin');
    const runs = await screen.findByRole('group', { name: 'In app: Run failed' });
    await user.click(within(runs).getByRole('radio', { name: 'On' }));
    await waitFor(() => expect(puts).toEqual([{ event: 'run_failed', kind: 'in_app', value: 'on' }]));
    const crit = screen.getByRole('group', { name: 'In app: Alert opened or worse: critical' });
    await user.click(within(crit).getByRole('radio', { name: 'Inherit' }));
    await waitFor(() => expect(puts).toContainEqual({ event: 'alert_critical', kind: 'in_app', value: 'inherit' }));
  });

  it('is read-only below an administrator', async () => {
    setup('operator');
    const crit = await screen.findByRole('group', { name: 'In app: Alert opened or worse: critical' });
    expect(crit).toBeDisabled();
    expect(screen.getByText('Only administrators of this organization can change the defaults.')).toBeInTheDocument();
  });

  it('shows the e-mail column once the installation delivers it', async () => {
    setup('admin', {
      kinds: [{ kind: 'in_app', available: true }, { kind: 'email', available: true }, { kind: 'push', available: false }],
      events: ['alert_critical'],
      cells: [cell('alert_critical', 'inherit', true, 'installation'), cell('alert_critical', 'on', true, 'org', 'email')],
    });
    const mail = await screen.findByRole('group', { name: 'E-mail: Alert opened or worse: critical' });
    expect(within(mail).getByRole('radio', { name: 'On' })).toBeChecked();
    expect(screen.getByTestId('resolves-alert_critical-email')).toHaveTextContent('E-mail: On · set by this organization');
    expect(screen.queryByRole('group', { name: /^Browser/ })).toBeNull();
    // An administrator's e-mail default reaches every member who has not
    // chosen otherwise, and the page says so.
    expect(screen.getByText('Turning e-mail on here sends mail to every member who has not chosen otherwise.')).toBeInTheDocument();
  });

  it('shows the e-mail column as the merged API sends it: e-mail inherits off, with the hint', async () => {
    // The shape GET returns with e-mail delivered (4.44b): both kinds per
    // event, e-mail ready, every e-mail cell inheriting the installation's
    // off.
    setup('admin', {
      kinds: [
        { kind: 'in_app', available: true, ready: true },
        { kind: 'email', available: true, ready: true },
        { kind: 'push', available: false, ready: false },
      ],
      events: DOC.events,
      cells: DOC.cells.flatMap((c) => [c, cell(c.event, 'inherit', false, 'installation', 'email')]),
    });
    expect(await screen.findByTestId('email-default-hint')).toHaveTextContent('sends mail to every member who has not chosen otherwise');
    for (const e of DOC.events) {
      expect(screen.getByTestId(`resolves-${e}-email`)).toHaveTextContent('E-mail: Off · default of this installation');
    }
    const mail = screen.getByRole('group', { name: 'E-mail: Run failed' });
    expect(within(mail).getByRole('radio', { name: 'Inherit' })).toBeChecked();
  });

  it('shows the browser column when push is available, with its hint (backlog 4.44c)', async () => {
    setup('admin', {
      kinds: [
        { kind: 'in_app', available: true, ready: true },
        { kind: 'email', available: false, ready: false },
        { kind: 'push', available: true, ready: true },
      ],
      events: DOC.events,
      cells: DOC.cells.flatMap((c) => [c, cell(c.event, 'inherit', c.event === 'alert_critical', 'installation', 'push')]),
    });
    expect(await screen.findByTestId('push-default-hint')).toHaveTextContent('reaches every member who turned browser notifications on');
    expect(screen.queryByTestId('email-default-hint')).toBeNull();
    expect(screen.getByTestId('resolves-alert_critical-push')).toHaveTextContent('Browser: On · default of this installation');
    expect(screen.getByRole('group', { name: 'Browser: Run failed' })).toBeInTheDocument();
  });

  it('shows an error when the organization cannot be read', async () => {
    mockApi({
      'GET /api/v1/orgs/acme': () => new Response(JSON.stringify({ detail: 'not a member' }), { status: 403, headers: { 'Content-Type': 'application/json' } }),
      'GET /api/v1/orgs/acme/settings/notification-defaults': DOC,
    });
    renderRoutes([{ path: '/settings/notification-defaults', component: OrgNotificationDefaultsPage }], '/o/acme/settings/notification-defaults');
    expect(await screen.findByText('You do not have access')).toBeInTheDocument();
  });

  it('speaks German', async () => {
    setup('admin', DOC, 'de');
    expect(await screen.findByTestId('resolves-alert_critical-in_app')).toHaveTextContent('Aus · von dieser Organisation festgelegt');
    expect(screen.getAllByText('Standard-Benachrichtigungen').length).toBeGreaterThan(0);
  });
});
