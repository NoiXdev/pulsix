import { describe, expect, it } from 'vitest';
import type { ReactNode } from 'react';
import { render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { ToastProvider } from '../../ui/toast.tsx';
import { mockApi, type MockRoute } from '../../test/mockApi.ts';
import type { Template } from '../../api/types.ts';
import { TemplateNotificationsTab } from './TemplateNotificationsTab.tsx';
import { template } from './templatePageTestKit.tsx';

const channels = {
  channels: [{ id: 'c1', kind: 'webhook', name: 'ops hook', enabled: true, revision: 1, created_at: '', updated_at: '' }],
  mail_available: true,
};
const hook = { id: 'c1', name: 'ops hook', kind: 'webhook' };
const tpl = template() as unknown as Template;

function renderIt(node: ReactNode) {
  const rootRoute = createRootRoute();
  const orgRoute = createRoute({ getParentRoute: () => rootRoute, path: '/o/$org' });
  const page = createRoute({ getParentRoute: () => orgRoute, path: '/templates/t1', component: () => node });
  const router = createRouter({
    routeTree: rootRoute.addChildren([orgRoute.addChildren([page])]),
    history: createMemoryHistory({ initialEntries: ['/o/acme/templates/t1'] }),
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

function routes(over: Record<string, MockRoute> = {}): Record<string, MockRoute> {
  return {
    'GET /api/v1/orgs/acme/job-templates/t1/notifications': { rules: [], all_runs: [] },
    'GET /api/v1/orgs/acme/notification-channels': channels,
    'GET /api/v1/orgs/acme/run-notifications': { rules: [] },
    ...over,
  };
}

describe('TemplateNotificationsTab (backlog 2.157)', () => {
  it('lists the organization run rules read-only with a link', async () => {
    mockApi(routes({ 'GET /api/v1/orgs/acme/run-notifications': { rules: [{ on: 'failure', channels: [hook] }] } }));
    renderIt(<TemplateNotificationsTab org="acme" template={tpl} role="admin" />);
    const list = await screen.findByRole('region', { name: 'Also applies: organization run rules' });
    expect(await within(list).findByText('→ ops hook')).toBeInTheDocument();
    expect(within(list).getByText('on failure')).toBeInTheDocument();
    expect(within(list).getByRole('link', { name: 'Organization run rules' })).toHaveAttribute('href', '/o/acme/settings/notifications');
    expect(within(list).queryByRole('checkbox')).not.toBeInTheDocument();
    expect(screen.getByText('Schedules and webhook triggers have their own notifications on top.')).toBeInTheDocument();
    // The template's own rules stay editable for an admin.
    expect(await screen.findByRole('checkbox', { name: 'ops hook on failure' })).toBeInTheDocument();
  });

  it('says where to add organization run rules when there are none', async () => {
    mockApi(routes());
    renderIt(<TemplateNotificationsTab org="acme" template={tpl} role="operator" />);
    expect(await screen.findByText('No organization run rules. Administrators add them under Settings → Notifications.')).toBeInTheDocument();
  });

  it('leaves the organization list out without channels.read', async () => {
    let asked = false;
    mockApi(
      routes({
        'GET /api/v1/orgs/acme/run-notifications': () => {
          asked = true;
          return { rules: [] };
        },
      }),
    );
    renderIt(<TemplateNotificationsTab org="acme" template={tpl} role="viewer" />);
    expect(await screen.findByText('No notifications — runs of this template appear in the activity feed only.')).toBeInTheDocument();
    expect(screen.queryByText('Also applies: organization run rules')).not.toBeInTheDocument();
    expect(screen.queryByRole('checkbox')).not.toBeInTheDocument();
    expect(asked).toBe(false);
  });

  it('shows the error state when the organization rules cannot be read', async () => {
    mockApi(routes({ 'GET /api/v1/orgs/acme/run-notifications': () => new Response(JSON.stringify({ detail: 'boom' }), { status: 500, headers: { 'Content-Type': 'application/json' } }) }));
    renderIt(<TemplateNotificationsTab org="acme" template={tpl} role="admin" />);
    const list = await screen.findByRole('region', { name: 'Also applies: organization run rules' });
    expect(await within(list).findByRole('alert')).toBeInTheDocument();
  });
});
