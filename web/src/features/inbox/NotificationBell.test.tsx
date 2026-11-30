import { describe, expect, it } from 'vitest';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { renderRoutes } from '../../test/renderRoutes.tsx';
import { NotificationBell } from './NotificationBell.tsx';

const NOW = new Date().toISOString();

const ITEMS = [
  {
    id: 'sum-1',
    event: 'alert_critical',
    summary: true,
    count: 37,
    subject: {},
    link: '',
    created_at: NOW,
    updated_at: NOW,
    read: false,
    children: [
      { id: 'c1', event: 'alert_critical', summary: false, count: 1, subject: { host: 'web-1', check: 'cpu' }, link: 'alerts?host=h1', created_at: NOW, updated_at: NOW, read: false },
    ],
  },
  {
    id: 'req-1',
    event: 'run_request_waiting',
    summary: false,
    count: 1,
    subject: { request_kind: 'run', template: 'deploy' },
    link: 'runs/requests/r1',
    created_at: NOW,
    updated_at: NOW,
    read: false,
  },
  {
    id: 'old-1',
    event: 'run_failed',
    summary: false,
    count: 1,
    subject: { template: 'nightly' },
    link: 'runs/j1',
    created_at: NOW,
    updated_at: NOW,
    read: true,
  },
];

function setup(counts = { unread: 2, others: [{ slug: 'beta', name: 'Beta Inc', count: 4 }] }) {
  const calls: string[] = [];
  mockApi({
    'GET /api/v1/auth/me/notifications/unread': (req: MockRequest) => {
      calls.push(`unread ${req.search.get('org')}`);
      return counts;
    },
    'GET /api/v1/auth/me/notifications': (req: MockRequest) => {
      calls.push(`list ${req.search.get('org')}`);
      return { ...counts, items: ITEMS };
    },
    'POST /api/v1/auth/me/notifications/req-1/read': () => {
      calls.push('read req-1');
      return {};
    },
    'POST /api/v1/auth/me/notifications/sum-1/read': () => {
      calls.push('read sum-1');
      return {};
    },
    'POST /api/v1/auth/me/notifications/read-all': (req: MockRequest) => {
      calls.push(`read-all ${req.search.get('org')}`);
      return {};
    },
  });
  const router = renderRoutes([{ path: '/hosts', component: () => <NotificationBell org="acme" /> }], '/o/acme/hosts');
  return { calls, router };
}

describe('NotificationBell', () => {
  it('shows the unread count and marks other organizations, without reading the list', async () => {
    const { calls } = setup();
    const bell = await screen.findByRole('button', { name: /Notifications, 2 unread/ });
    expect(bell).toHaveAccessibleName('Notifications, 2 unread. Unread notifications in other organizations');
    expect(within(bell).getByTestId('bell-count')).toHaveTextContent('2');
    expect(within(bell).getByTestId('bell-others')).toBeInTheDocument();
    expect(calls).toEqual(['unread acme']);
  });

  it('shows no badge when nothing is unread', async () => {
    setup({ unread: 0, others: [] });
    const bell = await screen.findByRole('button', { name: 'Notifications' });
    expect(within(bell).queryByTestId('bell-count')).toBeNull();
    expect(within(bell).queryByTestId('bell-others')).toBeNull();
  });

  it('lists the notifications and opens one: marks it read and goes to its page', async () => {
    const user = userEvent.setup();
    const { calls, router } = setup();
    await user.click(await screen.findByRole('button', { name: /Notifications, 2 unread/ }));
    const dialog = await screen.findByRole('dialog', { name: 'Notifications' });
    await within(dialog).findByText('Run request waits for approval: deploy');
    expect(within(dialog).getByText('37 critical alerts')).toBeInTheDocument();
    expect(within(dialog).getByText('Run failed: nightly')).toBeInTheDocument();
    expect(within(dialog).getByText('Beta Inc')).toBeInTheDocument();

    await user.click(within(dialog).getByText('Run request waits for approval: deploy'));
    await waitFor(() => expect(calls).toContain('read req-1'));
    await waitFor(() => expect(router.state.location.pathname).toBe('/o/acme/runs/requests/r1'));
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('opens a summary to its notifications, and one of them to its page', async () => {
    const user = userEvent.setup();
    const { calls, router } = setup();
    await user.click(await screen.findByRole('button', { name: /Notifications, 2 unread/ }));
    const dialog = await screen.findByRole('dialog', { name: 'Notifications' });
    const summary = await within(dialog).findByRole('button', { name: /37 critical alerts/ });
    expect(summary).toHaveAttribute('aria-expanded', 'false');
    await user.click(summary);
    expect(summary).toHaveAttribute('aria-expanded', 'true');
    await waitFor(() => expect(calls).toContain('read sum-1'));
    expect(within(dialog).getByText('and 36 more')).toBeInTheDocument();
    await user.click(within(dialog).getByRole('button', { name: 'Critical: cpu on web-1' }));
    await waitFor(() => expect(router.state.location.href).toBe('/o/acme/alerts?host=h1'));
  });

  it('marks all read for the organization', async () => {
    const user = userEvent.setup();
    const { calls } = setup();
    await user.click(await screen.findByRole('button', { name: /Notifications, 2 unread/ }));
    const dialog = await screen.findByRole('dialog', { name: 'Notifications' });
    await user.click(await within(dialog).findByRole('button', { name: 'Mark all read' }));
    await waitFor(() => expect(calls).toContain('read-all acme'));
  });

  it('speaks German', async () => {
    mockApi({
      'GET /api/v1/auth/me/notifications/unread': { unread: 1, others: [] },
    });
    renderRoutes([{ path: '/hosts', component: () => <NotificationBell org="acme" /> }], '/o/acme/hosts', undefined, 'de');
    expect(await screen.findByRole('button', { name: 'Benachrichtigungen, 1 ungelesen' })).toBeInTheDocument();
  });
});
