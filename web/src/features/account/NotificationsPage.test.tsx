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
    { kind: 'in_app', available: true },
    { kind: 'email', available: false },
    { kind: 'push', available: false },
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

function setup(doc: unknown = DOC) {
  const puts: unknown[] = [];
  mockApi({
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
});
