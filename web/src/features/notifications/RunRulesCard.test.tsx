import { describe, expect, it } from 'vitest';
import type { ReactNode } from 'react';
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { ToastProvider } from '../../ui/toast.tsx';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { RunRulesCard } from './RunRulesCard.tsx';

const channels = {
  channels: [
    { id: 'c1', kind: 'webhook', name: 'ops hook', enabled: true, revision: 1, created_at: '', updated_at: '' },
    { id: 'c2', kind: 'email', name: 'ops mail', enabled: true, revision: 1, created_at: '', updated_at: '' },
  ],
  mail_available: true,
};

function renderIt(node: ReactNode) {
  const rootRoute = createRootRoute();
  const orgRoute = createRoute({ getParentRoute: () => rootRoute, path: '/o/$org' });
  const page = createRoute({ getParentRoute: () => orgRoute, path: '/settings', component: () => node });
  const router = createRouter({
    routeTree: rootRoute.addChildren([orgRoute.addChildren([page])]),
    history: createMemoryHistory({ initialEntries: ['/o/acme/settings'] }),
  });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ToastProvider>
        <RouterProvider router={router} />
      </ToastProvider>
    </QueryClientProvider>,
  );
}

describe('RunRulesCard (backlog 2.157)', () => {
  it('an administrator edits the organization run rules', async () => {
    const user = userEvent.setup();
    let put: unknown;
    mockApi({
      'GET /api/v1/orgs/acme/run-notifications': { rules: [] },
      'GET /api/v1/orgs/acme/notification-channels': channels,
      'PUT /api/v1/orgs/acme/run-notifications': (req: MockRequest) => {
        put = req.body;
        return { rules: [] };
      },
    });
    renderIt(<RunRulesCard org="acme" canWrite />);
    expect(await screen.findByText('Run rules')).toBeInTheDocument();
    await user.click(await screen.findByRole('checkbox', { name: 'ops hook on failure' }));
    // A schedule's skipped / missed has no meaning for a run.
    expect(screen.queryByRole('checkbox', { name: 'ops hook skipped / missed' })).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Save notifications' }));
    await waitFor(() => expect(put).toEqual({ rules: [{ on: 'failure', channels: ['c1'] }] }));
  });

  it('readers see the rules as text', async () => {
    mockApi({
      'GET /api/v1/orgs/acme/run-notifications': { rules: [{ on: 'failure', channels: [{ id: 'c1', name: 'ops hook', kind: 'webhook' }] }] },
    });
    renderIt(<RunRulesCard org="acme" canWrite={false} />);
    expect(await screen.findByText('→ ops hook')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Save notifications' })).not.toBeInTheDocument();
  });
});
