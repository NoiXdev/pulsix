import { describe, expect, it } from 'vitest';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { renderRoutes } from '../../test/renderRoutes.tsx';
import { InstanceNotificationDefaultsPage } from './InstanceNotificationDefaultsPage.tsx';

const cell = (event: string, value: string) => ({ event, kind: 'in_app', value, effective: value === 'on', source: 'installation' });

const DOC = {
  kinds: [
    { kind: 'in_app', available: true },
    { kind: 'email', available: false },
    { kind: 'push', available: false },
  ],
  events: ['alert_critical', 'run_failed'],
  cells: [cell('alert_critical', 'on'), cell('run_failed', 'off')],
};

function setup(doc: unknown = DOC) {
  const puts: unknown[] = [];
  mockApi({
    'GET /api/v1/admin/settings/notification-defaults': doc,
    'PUT /api/v1/admin/settings/notification-defaults': (req: MockRequest) => {
      puts.push(req.body);
      return DOC;
    },
  });
  renderRoutes([{ path: '/settings/instance-notification-defaults', component: InstanceNotificationDefaultsPage }], '/o/acme/settings/instance-notification-defaults');
  return puts;
}

describe('InstanceNotificationDefaultsPage', () => {
  it('offers on and off only and saves a cell at once', async () => {
    const user = userEvent.setup();
    const puts = setup();
    const runs = await screen.findByRole('group', { name: 'In app: Run failed' });
    expect(within(runs).getByRole('radio', { name: 'Off' })).toBeChecked();
    expect(within(runs).queryByRole('radio', { name: 'Inherit' })).toBeNull();
    expect(screen.getByTestId('resolves-alert_critical-in_app')).toHaveTextContent('On · default of this installation');
    await user.click(within(runs).getByRole('radio', { name: 'On' }));
    await waitFor(() => expect(puts).toEqual([{ event: 'run_failed', kind: 'in_app', value: 'on' }]));
    expect(screen.queryByText(/sends mail to every person/)).toBeNull();
  });

  it('says what an e-mail default does once e-mail is delivered', async () => {
    setup({
      ...DOC,
      kinds: [
        { kind: 'in_app', available: true },
        { kind: 'email', available: true },
        { kind: 'push', available: false },
      ],
      cells: [...DOC.cells, { event: 'alert_critical', kind: 'email', value: 'off', effective: false, source: 'installation' }],
    });
    expect(await screen.findByText('Turning e-mail on here sends mail to every person who has not chosen otherwise.')).toBeInTheDocument();
  });
});
