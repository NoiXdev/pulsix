import { describe, expect, it } from 'vitest';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { ToastProvider } from '../../ui/toast.tsx';
import { ConfirmProvider } from '../../ui/confirm.tsx';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { HostChecksCard } from './HostChecksCard.tsx';

const NOW = '2026-09-27T12:00:00Z';

const value = (over: Record<string, unknown>) => ({ item: '', at: NOW, stale: false, state: 'ok', state_stale: false, flapping: false, ignored: false, ...over });
const check = (over: Record<string, unknown>) => ({
  definition_id: 'd1',
  params: {},
  interval_seconds: 60,
  enabled: true,
  origin: 'seed',
  source: 'org',
  values: [],
  ...over,
});

const CHECKS = {
  host_id: 'h1',
  monitored: true,
  checks: [
    check({
      key: 'network',
      plugin: 'network',
      values: [
        value({ item: 'eth0', metric: 'net.rx_bytes_per_s', value: 10 }),
        value({ item: 'eth1', metric: 'net.rx_bytes_per_s', value: 30 }),
        value({ item: 'eth0', metric: 'net.rx_errors_per_s', value: 0 }),
      ],
    }),
    check({ key: 'disk', plugin: 'disk', values: [value({ item: '/', metric: 'disk.used_pct', value: 40 })] }),
  ],
};

function renderCard(opts: { canRead?: boolean; canWrite?: boolean; frozen?: boolean } = {}) {
  const { canRead = true, canWrite = true, frozen = false } = opts;
  const rootRoute = createRootRoute();
  const orgRoute = createRoute({ getParentRoute: () => rootRoute, path: '/o/$org' });
  const hostRoute = createRoute({
    getParentRoute: () => orgRoute,
    path: '/hosts/$id',
    component: () => <HostChecksCard org="acme" hostId="h1" canRead={canRead} canWrite={canWrite} frozen={frozen} />,
  });
  const router = createRouter({
    routeTree: rootRoute.addChildren([orgRoute.addChildren([hostRoute])]),
    history: createMemoryHistory({ initialEntries: ['/o/acme/hosts/h1'] }),
  });
  return render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <ToastProvider>
        <ConfirmProvider>
          <RouterProvider router={router} />
        </ConfirmProvider>
      </ToastProvider>
    </QueryClientProvider>,
  );
}

function mock(asked: string[]) {
  mockApi({
    'GET /api/v1/orgs/acme/hosts/h1/checks': CHECKS,
    'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
    'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
    'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
    'GET /api/v1/orgs/acme/settings/monitoring': { settings: { client_absent_days: 14, retention_days: 7, retention_max_days: 365, retention_effective_days: 7 } },
    'GET /api/v1/orgs/acme/hosts/h1/metrics/items': (req: MockRequest) => {
      asked.push(`items ${req.search.get('metric')}`);
      return { check: 'network', metric: req.search.get('metric'), range: '1h', mode: 'overlay', from: NOW, to: NOW, total_items: 2, series: [], points: [] };
    },
    'GET /api/v1/orgs/acme/hosts/h1/metrics': (req: MockRequest) => {
      asked.push(`one ${req.search.get('item')}`);
      return { check: 'network', item: req.search.get('item'), metric: req.search.get('metric'), range: '1h', from: NOW, to: NOW, points: [] };
    },
  });
}

describe('HostChecksCard — all items (backlog 3.164)', () => {
  it('offers an all-items chart for a metric several items report, and keeps one graph open', async () => {
    const user = userEvent.setup();
    const asked: string[] = [];
    mock(asked);
    renderCard();
    await user.click(await screen.findByRole('button', { name: 'network' }));

    const section = screen.getByRole('region', { name: 'All items' });
    // The error rate has one item, so only the receive rate is offered.
    expect(within(section).getByText('net.rx_bytes_per_s · 2 items')).toBeInTheDocument();
    expect(within(section).queryByText(/net.rx_errors_per_s/)).not.toBeInTheDocument();

    const all = screen.getByRole('button', { name: 'Chart all items of network net.rx_bytes_per_s' });
    await user.click(all);
    expect(all).toHaveAttribute('aria-expanded', 'true');
    await waitFor(() => expect(asked).toContain('items net.rx_bytes_per_s'));
    expect(await screen.findByRole('group', { name: 'Chart mode' })).toBeInTheDocument();

    // Opening a single graph closes the all-items chart, and back.
    const one = screen.getByRole('button', { name: 'Graph network eth0 net.rx_bytes_per_s' });
    await user.click(one);
    expect(one).toHaveAttribute('aria-expanded', 'true');
    expect(all).toHaveAttribute('aria-expanded', 'false');
    await user.click(all);
    expect(all).toHaveAttribute('aria-expanded', 'true');
    expect(one).toHaveAttribute('aria-expanded', 'false');

    await user.click(all);
    expect(all).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByRole('group', { name: 'Chart mode' })).not.toBeInTheDocument();
  });

  it('offers nothing for a check with a single item', async () => {
    const user = userEvent.setup();
    mock([]);
    renderCard();
    await user.click(await screen.findByRole('button', { name: 'disk' }));
    expect(screen.getByText('/ disk.used_pct')).toBeInTheDocument();
    expect(screen.queryByRole('region', { name: 'All items' })).not.toBeInTheDocument();
  });
});
