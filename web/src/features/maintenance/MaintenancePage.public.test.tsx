import { describe, expect, it } from 'vitest';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { ToastProvider } from '../../ui/toast.tsx';
import { ConfirmProvider } from '../../ui/confirm.tsx';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { pickDateTime } from '../../test/pickDateTime.ts';
import { pickOption } from '../../test/pickOption.ts';
import { chooseRowAction } from '../../test/wholeList.ts';
import { MaintenancePage } from './MaintenancePage.tsx';
import { VisibilitySection, type VisibilityValue } from './VisibilitySection.tsx';
import type { MaintenanceWindow } from '../../api/types.ts';

/* Public maintenance (plan 5A-3 R7, R12): the Visibility section of the
 * window dialog and the list's Visibility column. */

const org = (role: string) => ({ org: { id: 'o', name: 'Acme', slug: 'acme', role, created_at: '' } });
const pages = {
  pages: [
    { id: 'p1', name: 'Customer status', slug: 'customer', published: true },
    { id: 'p2', name: 'Draft page', slug: 'draft-page', published: false },
  ],
  address: { available: true, mode: 'path' },
};
const announced: MaintenanceWindow = {
  id: 'w5', name: 'db upgrade', target_kind: 'org', reason: 'maintenance', starts_at: '2026-12-05T01:00:00Z', ends_at: '2026-12-05T03:00:00Z',
  active_now: false, revision: 2, created_at: '', updated_at: '', visibility: 'public', public_title: 'Database upgrade', public_text: 'Line one\nLine two',
  public_pages: [{ id: 'p1', name: 'Customer status' }],
};
const orphan: MaintenanceWindow = { ...announced, id: 'w6', name: 'orphan', public_pages: [] };

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const rootRoute = createRootRoute();
  const orgRoute = createRoute({ getParentRoute: () => rootRoute, path: '/o/$org' });
  const page = createRoute({ getParentRoute: () => orgRoute, path: '/maintenance', component: MaintenancePage });
  const router = createRouter({
    routeTree: rootRoute.addChildren([orgRoute.addChildren([page])]),
    history: createMemoryHistory({ initialEntries: ['/o/acme/maintenance'] }),
  });
  return render(
    <QueryClientProvider client={qc}>
      <ConfirmProvider>
        <ToastProvider>
          <RouterProvider router={router} />
        </ToastProvider>
      </ConfirmProvider>
    </QueryClientProvider>,
  );
}

describe('public maintenance windows', () => {
  it('shows each window’s visibility and flags one on no page', async () => {
    mockApi({ 'GET /api/v1/orgs/acme': org('viewer'), 'GET /api/v1/orgs/acme/maintenance-windows': { windows: [announced, orphan] } });
    renderPage();
    const row = (await screen.findByText('db upgrade')).closest('[data-list-row]') as HTMLElement;
    expect(within(row).getByText('public · 1 page')).toBeInTheDocument();
    const flagged = (screen.getByText('orphan').closest('[data-list-row]') as HTMLElement);
    expect(within(flagged).getByText('public · on no page').style.color).toBe('var(--px-warn)');
  });

  it('creates a public window on a chosen page', async () => {
    const user = userEvent.setup();
    let posted: Record<string, unknown> | undefined;
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/maintenance-windows': { windows: [] },
      'GET /api/v1/orgs/acme/hosts': { hosts: [], next_cursor: '' },
      'GET /api/v1/orgs/acme/inventory/groups': { groups: [] },
      'GET /api/v1/orgs/acme/status-pages': pages,
      'POST /api/v1/orgs/acme/maintenance-windows': (req: MockRequest) => {
        posted = req.body as Record<string, unknown>;
        return { window: announced };
      },
    });
    renderPage();
    await user.click(await screen.findByRole('button', { name: 'New window' }));
    const dialog = screen.getByRole('dialog', { name: 'New window' });
    await user.type(within(dialog).getByLabelText('Name'), 'db upgrade');
    await pickDateTime(user, within(dialog), 'From', '10:00');
    await pickDateTime(user, within(dialog), 'Until', '12:00');
    expect(within(dialog).getByText(/Only your organization sees this window/)).toBeInTheDocument();
    await user.click(within(dialog).getByRole('radio', { name: 'Public' }));
    await user.type(within(dialog).getByLabelText('Public title'), 'Database upgrade');
    await user.type(within(dialog).getByLabelText('Public text'), 'Line one{Enter}Line two');
    expect(await within(dialog).findByText('not published')).toBeInTheDocument();
    await user.click(within(dialog).getByRole('checkbox', { name: /Customer status/ }));
    await user.click(within(dialog).getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(posted?.visibility).toBe('public'));
    expect(posted).toMatchObject({ public_title: 'Database upgrade', public_text: 'Line one\nLine two', page_ids: ['p1'] });
  });

  it('hides the section for a silence and sends it internal', async () => {
    const user = userEvent.setup();
    let posted: Record<string, unknown> | undefined;
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/maintenance-windows': { windows: [] },
      'GET /api/v1/orgs/acme/hosts': { hosts: [], next_cursor: '' },
      'GET /api/v1/orgs/acme/inventory/groups': { groups: [] },
      'GET /api/v1/orgs/acme/status-pages': pages,
      'POST /api/v1/orgs/acme/maintenance-windows': (req: MockRequest) => {
        posted = req.body as Record<string, unknown>;
        return { window: announced };
      },
    });
    renderPage();
    await user.click(await screen.findByRole('button', { name: 'New window' }));
    const dialog = screen.getByRole('dialog', { name: 'New window' });
    await user.type(within(dialog).getByLabelText('Name'), 'mute');
    await user.click(within(dialog).getByRole('radio', { name: 'Public' }));
    await pickOption(within(dialog), 'Why', { value: 'silence' });
    expect(within(dialog).queryByRole('radio', { name: 'Public' })).not.toBeInTheDocument();
    await pickDateTime(user, within(dialog), 'From', '10:00');
    await pickDateTime(user, within(dialog), 'Until', '12:00');
    await user.click(within(dialog).getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(posted?.visibility).toBe('internal'));
    expect(posted).not.toHaveProperty('page_ids');
  });

  it('warns that saving a public window as a silence withdraws it', async () => {
    const user = userEvent.setup();
    let put: Record<string, unknown> | undefined;
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/maintenance-windows': { windows: [announced] },
      'GET /api/v1/orgs/acme/hosts': { hosts: [], next_cursor: '' },
      'GET /api/v1/orgs/acme/inventory/groups': { groups: [] },
      'GET /api/v1/orgs/acme/status-pages': pages,
      'PUT /api/v1/orgs/acme/maintenance-windows/w5': (req: MockRequest) => {
        put = req.body as Record<string, unknown>;
        return { window: announced };
      },
    });
    renderPage();
    await chooseRowAction(user, 'db upgrade', 'Edit');
    const dialog = screen.getByRole('dialog', { name: 'Edit db upgrade' });
    expect(within(dialog).queryByText(/withdraws its public announcement/)).not.toBeInTheDocument();
    await pickOption(within(dialog), 'Why', { value: 'silence' });
    expect(within(dialog).getByText(/Saving it as a silence withdraws its public announcement/)).toBeInTheDocument();
    await user.click(within(dialog).getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(put?.visibility).toBe('internal'));
  });

  it('warns about a public window whose pages were deleted', async () => {
    const user = userEvent.setup();
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/maintenance-windows': { windows: [orphan] },
      'GET /api/v1/orgs/acme/hosts': { hosts: [], next_cursor: '' },
      'GET /api/v1/orgs/acme/inventory/groups': { groups: [] },
      'GET /api/v1/orgs/acme/status-pages': pages,
    });
    renderPage();
    await chooseRowAction(user, 'orphan', 'Edit');
    const dialog = screen.getByRole('dialog', { name: 'Edit orphan' });
    expect(within(dialog).getByRole('radio', { name: 'Public' })).toHaveAttribute('aria-checked', 'true');
    expect(within(dialog).getByText(/It is shown on no page until you pick one/)).toBeInTheDocument();
    expect(within(dialog).getByLabelText('Public title')).toHaveValue('Database upgrade');
  });
});

describe('VisibilitySection', () => {
  it('offers no public option without permission to edit status pages', () => {
    const value: VisibilityValue = { visibility: 'internal', title: '', text: '', pageIds: [] };
    mockApi({});
    render(
      <QueryClientProvider client={new QueryClient()}>
        <VisibilitySection org="acme" value={value} onChange={() => {}} canPublish={false} canReadPages={false} orphaned={false} />
      </QueryClientProvider>,
    );
    expect(screen.getByRole('radio', { name: 'Public' })).toBeDisabled();
    expect(screen.getByText(/needs permission to edit status pages/)).toBeInTheDocument();
  });
});
