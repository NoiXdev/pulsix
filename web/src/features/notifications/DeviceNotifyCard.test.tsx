import { describe, expect, it } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { ToastProvider } from '../../ui/toast.tsx';
import { ConfirmProvider } from '../../ui/confirm.tsx';
import { I18nProvider } from '../../i18n/I18nProvider.tsx';
import { mockApi } from '../../test/mockApi.ts';
import { DeviceNotifyCard } from './RunRequestNotifyCard.tsx';

const off = { notifications: { channels: [] } };
const channels = [{ id: 'c1', name: 'Approvers chat', enabled: true }] as never[];

function renderIt(locale?: 'de') {
  const rootRoute = createRootRoute();
  const orgRoute = createRoute({ getParentRoute: () => rootRoute, path: '/o/$org' });
  const page = createRoute({
    getParentRoute: () => orgRoute,
    path: '/settings/notifications',
    component: () => <DeviceNotifyCard org="acme" channels={channels} canWrite />,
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

describe('DeviceNotifyCard', () => {
  it('saves the channels for devices waiting for approval', async () => {
    const user = userEvent.setup();
    const puts: unknown[] = [];
    mockApi({
      'GET /api/v1/orgs/acme/device-notifications': off,
      'GET /api/v1/orgs/acme/oncall-rotations': { rotations: [] },
      'PUT /api/v1/orgs/acme/device-notifications': (req: { body?: unknown }) => {
        puts.push(req.body);
        return off;
      },
    });
    renderIt();
    expect(await screen.findByRole('region', { name: 'Devices waiting for approval' })).toBeInTheDocument();
    await user.click(screen.getByRole('checkbox', { name: /Approvers chat/ }));
    await user.click(screen.getByRole('button', { name: 'Save device notifications' }));
    await waitFor(() => expect(puts).toEqual([{ channels: ['c1'] }]));
    expect(await screen.findByText('Device notifications saved')).toBeInTheDocument();
  });

  it('speaks German', async () => {
    mockApi({ 'GET /api/v1/orgs/acme/device-notifications': off, 'GET /api/v1/orgs/acme/oncall-rotations': { rotations: [] } });
    renderIt('de');
    expect(await screen.findByRole('region', { name: 'Geräte, die auf Freigabe warten' })).toBeInTheDocument();
  });
});
