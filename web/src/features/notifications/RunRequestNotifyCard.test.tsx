import { describe, expect, it } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { ToastProvider } from '../../ui/toast.tsx';
import { ConfirmProvider } from '../../ui/confirm.tsx';
import { I18nProvider } from '../../i18n/I18nProvider.tsx';
import { mockApi } from '../../test/mockApi.ts';
import { RunRequestNotifyCard } from './RunRequestNotifyCard.tsx';

const off = { notifications: { channels: [] } };
const rotations = { rotations: [{ id: 'r1', name: 'primary' }] };
const channels = [
  { id: 'c1', name: 'Approvers chat', enabled: true },
  { id: 'c2', name: 'Old mail', enabled: false },
] as never[];

function renderIt(canWrite: boolean, locale?: 'de') {
  const rootRoute = createRootRoute();
  const orgRoute = createRoute({ getParentRoute: () => rootRoute, path: '/o/$org' });
  const page = createRoute({
    getParentRoute: () => orgRoute,
    path: '/settings/notifications',
    component: () => <RunRequestNotifyCard org="acme" channels={channels} canWrite={canWrite} />,
  });
  const router = createRouter({
    routeTree: rootRoute.addChildren([orgRoute.addChildren([page])]),
    history: createMemoryHistory({ initialEntries: ['/o/acme/settings/notifications'] }),
  });
  const tree = (
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <ToastProvider>
        <ConfirmProvider>
          <RouterProvider router={router} />
        </ConfirmProvider>
      </ToastProvider>
    </QueryClientProvider>
  );
  return render(locale ? <I18nProvider locale={locale}>{tree}</I18nProvider> : tree);
}

describe('RunRequestNotifyCard', () => {
  it('says it is off and saves the chosen channels and window', async () => {
    const user = userEvent.setup();
    const puts: unknown[] = [];
    mockApi({
      'GET /api/v1/orgs/acme/run-request-notifications': off,
      'GET /api/v1/orgs/acme/oncall-rotations': rotations,
      'PUT /api/v1/orgs/acme/run-request-notifications': (req: { body?: unknown }) => {
        puts.push(req.body);
        return off;
      },
    });
    renderIt(true);
    expect(await screen.findByRole('region', { name: 'Run requests' })).toBeInTheDocument();
    expect(screen.getByText('Off: no channel and no rotation chosen.')).toBeInTheDocument();
    expect(screen.getByText('(disabled)')).toBeInTheDocument();
    const save = screen.getByRole('button', { name: 'Save request notifications' });
    expect(save).toBeDisabled();

    await user.click(screen.getByRole('checkbox', { name: /Approvers chat/ }));
    await user.click(screen.getByRole('switch', { name: 'Only send during a window' }));
    expect(screen.getByText(/A request made while the window is shut is announced when it next opens\./)).toBeInTheDocument();
    await user.click(save);
    await waitFor(() => expect(puts).toHaveLength(1));
    expect(puts[0]).toEqual({
      channels: ['c1'],
      window: { cron: '0 8 * * 1,2,3,4,5', duration_seconds: 36000, timezone: expect.any(String) },
    });
    expect(await screen.findByText('Run request notifications saved')).toBeInTheDocument();
  });

  it('shows the reason the server refuses a setting', async () => {
    const user = userEvent.setup();
    mockApi({
      'GET /api/v1/orgs/acme/run-request-notifications': off,
      'GET /api/v1/orgs/acme/oncall-rotations': rotations,
      'PUT /api/v1/orgs/acme/run-request-notifications': () =>
        new Response(JSON.stringify({ status: 400, detail: 'invalid run request notification setting: unknown channel c1' }), {
          status: 400,
          headers: { 'Content-Type': 'application/problem+json' },
        }),
    });
    renderIt(true);
    await user.click(await screen.findByRole('checkbox', { name: /Approvers chat/ }));
    await user.click(screen.getByRole('button', { name: 'Save request notifications' }));
    expect(await screen.findByText('invalid run request notification setting: unknown channel c1')).toBeInTheDocument();
    expect(screen.queryByText('Run request notifications saved')).not.toBeInTheDocument();
  });

  it('will not save a window without a day', async () => {
    const user = userEvent.setup();
    mockApi({
      'GET /api/v1/orgs/acme/run-request-notifications': off,
      'GET /api/v1/orgs/acme/oncall-rotations': rotations,
    });
    renderIt(true);
    await user.click(await screen.findByRole('switch', { name: 'Only send during a window' }));
    for (const day of ['Mon', 'Tue', 'Wed', 'Thu', 'Fri']) {
      await user.click(screen.getByRole('checkbox', { name: day }));
    }
    expect(screen.getByText('Pick at least one day for the window.')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Save request notifications' })).toBeDisabled();
  });

  it('shows the stored setting read-only without the write right, in German too', async () => {
    mockApi({
      'GET /api/v1/orgs/acme/run-request-notifications': {
        notifications: { channels: [{ id: 'c1', name: 'Approvers chat', kind: 'webhook', enabled: true }], rotation: { id: 'r1', name: 'primary' } },
      },
      'GET /api/v1/orgs/acme/oncall-rotations': rotations,
    });
    renderIt(false, 'de');
    expect(await screen.findByRole('region', { name: 'Laufanfragen' })).toBeInTheDocument();
    expect(screen.getByRole('checkbox', { name: /Approvers chat/ })).toBeChecked();
    expect(screen.getByRole('checkbox', { name: /Approvers chat/ })).toBeDisabled();
    expect(screen.queryByRole('button', { name: 'Anfrage-Benachrichtigungen speichern' })).not.toBeInTheDocument();
  });
});
