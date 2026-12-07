import { describe, expect, it } from 'vitest';
import type { ReactNode } from 'react';
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { ToastProvider } from '../../ui/toast.tsx';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { TriggerNotifications } from '../triggers/TriggerNotifications.tsx';
import { TemplateNotifications } from '../templates/TemplateNotifications.tsx';

const channels = {
  channels: [
    { id: 'c1', kind: 'webhook', name: 'ops hook', enabled: true, revision: 1, created_at: '', updated_at: '' },
    { id: 'c2', kind: 'email', name: 'ops mail', enabled: true, revision: 1, created_at: '', updated_at: '' },
  ],
  mail_available: true,
};
const rules = { rules: [{ on: 'failure', channels: [{ id: 'c1', name: 'ops hook', kind: 'webhook' }] }] };

/** The guard a failed query renders navigates on a 401, so the editors
 * render inside a minimal router, as ScheduleNotifications' tests do. */
function renderIt(node: ReactNode) {
  const rootRoute = createRootRoute();
  const orgRoute = createRoute({ getParentRoute: () => rootRoute, path: '/o/$org' });
  const page = createRoute({ getParentRoute: () => orgRoute, path: '/templates', component: () => node });
  const router = createRouter({
    routeTree: rootRoute.addChildren([orgRoute.addChildren([page])]),
    history: createMemoryHistory({ initialEntries: ['/o/acme/templates'] }),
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

describe('TriggerNotifications (backlog 2.72)', () => {
  it('edits a trigger’s rules over a run’s outcomes only', async () => {
    const user = userEvent.setup();
    let put: unknown;
    mockApi({
      'GET /api/v1/orgs/acme/triggers/t1/notifications': rules,
      'GET /api/v1/orgs/acme/notification-channels': channels,
      'PUT /api/v1/orgs/acme/triggers/t1/notifications': (req: MockRequest) => {
        put = req.body;
        return rules;
      },
    });
    renderIt(<TriggerNotifications org="acme" triggerId="t1" canWrite />);
    expect(await screen.findByRole('checkbox', { name: 'ops hook on failure' })).toBeChecked();
    expect(screen.getByText("Notifications for this trigger's runs")).toBeInTheDocument();
    // A schedule's skipped / missed has no meaning for a trigger's runs.
    expect(screen.queryByRole('checkbox', { name: 'ops hook skipped / missed' })).not.toBeInTheDocument();
    await user.click(screen.getByRole('checkbox', { name: 'ops mail on success' }));
    await user.click(screen.getByRole('button', { name: 'Save notifications' }));
    await waitFor(() =>
      expect(put).toEqual({
        rules: [
          { on: 'failure', channels: ['c1'] },
          { on: 'success', channels: ['c2'] },
        ],
      }),
    );
  });

  it('shows the rules as text without the right to change them', async () => {
    mockApi({ 'GET /api/v1/orgs/acme/triggers/t1/notifications': rules });
    renderIt(<TriggerNotifications org="acme" triggerId="t1" canWrite={false} />);
    expect(await screen.findByText('→ ops hook')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Save notifications' })).not.toBeInTheDocument();
  });
});

describe('TemplateNotifications (backlog 2.72, 2.157)', () => {
  const tplRules = { rules: [{ on: 'failure', channels: [{ id: 'c1', name: 'ops hook', kind: 'webhook' }] }], all_runs: [] };

  it('sends all_runs for rows set to All runs; a new rule starts on All runs', async () => {
    const user = userEvent.setup();
    let put: unknown;
    mockApi({
      'GET /api/v1/orgs/acme/job-templates/tp1/notifications': tplRules,
      'GET /api/v1/orgs/acme/notification-channels': channels,
      'PUT /api/v1/orgs/acme/job-templates/tp1/notifications': (req: MockRequest) => {
        put = req.body;
        return tplRules;
      },
    });
    renderIt(<TemplateNotifications org="acme" templateId="tp1" canWrite />);
    expect(await screen.findByRole('combobox', { name: 'ops hook Applies to' })).toHaveValue('Manual runs only');
    expect(screen.getByText("Notifications for this template's runs")).toBeInTheDocument();
    expect(screen.getByText(/all runs of this template or only the runs started by hand or by an approved run request/)).toBeInTheDocument();
    expect(screen.getByText(/A retry's follow-ups keep the notifications of the run it retries/)).toBeInTheDocument();
    // A row in no rule has nothing to apply to.
    expect(screen.getByRole('combobox', { name: 'ops mail Applies to' })).toBeDisabled();
    await user.click(screen.getByRole('checkbox', { name: 'ops mail on success' }));
    expect(screen.getByRole('combobox', { name: 'ops mail Applies to' })).toHaveValue('All runs');
    await user.click(screen.getByRole('button', { name: 'Save notifications' }));
    await waitFor(() =>
      expect(put).toEqual({
        rules: [
          { on: 'failure', channels: ['c1'] },
          { on: 'success', channels: ['c2'] },
        ],
        all_runs: ['c2'],
      }),
    );
    expect(await screen.findByText('Notifications saved')).toBeInTheDocument();
  });

  it('changes a row’s scope and leaves channels in no rule out', async () => {
    const user = userEvent.setup();
    let put: unknown;
    mockApi({
      'GET /api/v1/orgs/acme/job-templates/tp1/notifications': { ...tplRules, all_runs: ['c1'] },
      'GET /api/v1/orgs/acme/notification-channels': channels,
      'PUT /api/v1/orgs/acme/job-templates/tp1/notifications': (req: MockRequest) => {
        put = req.body;
        return tplRules;
      },
    });
    renderIt(<TemplateNotifications org="acme" templateId="tp1" canWrite />);
    const hook = await screen.findByRole('combobox', { name: 'ops hook Applies to' });
    expect(hook).toHaveValue('All runs');
    await user.click(hook);
    await user.click(screen.getByRole('option', { name: 'Manual runs only' }));
    expect(hook).toHaveValue('Manual runs only');
    await user.click(screen.getByRole('button', { name: 'Save notifications' }));
    await waitFor(() => expect(put).toEqual({ rules: [{ on: 'failure', channels: ['c1'] }], all_runs: [] }));
  });

  it('shows each channel’s scope to readers', async () => {
    mockApi({ 'GET /api/v1/orgs/acme/job-templates/tp1/notifications': { ...tplRules, all_runs: ['c1'] } });
    renderIt(<TemplateNotifications org="acme" templateId="tp1" canWrite={false} />);
    expect(await screen.findByText('→ ops hook (All runs)')).toBeInTheDocument();
  });

  it('says when no rule is set', async () => {
    mockApi({ 'GET /api/v1/orgs/acme/job-templates/tp1/notifications': { rules: [], all_runs: [] } });
    renderIt(<TemplateNotifications org="acme" templateId="tp1" canWrite={false} />);
    expect(await screen.findByText('No notifications — runs of this template appear in the activity feed only.')).toBeInTheDocument();
  });
});
