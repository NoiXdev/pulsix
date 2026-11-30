import { describe, expect, it, vi } from 'vitest';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { ToastProvider } from '../../ui/toast.tsx';
import { ConfirmProvider } from '../../ui/confirm.tsx';
import { I18nProvider } from '../../i18n/I18nProvider.tsx';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { acceptConfirm } from '../../test/confirmDialog.ts';
import { AgentsPage } from './AgentsPage.tsx';

vi.mock('../../lib/clipboard.ts', () => ({ copyText: vi.fn(async () => true) }));
import { copyText } from '../../lib/clipboard.ts';

const org = (role: string, extras?: string[]) => ({
  org: { id: 'o', name: 'Acme GmbH', slug: 'acme', role, created_at: '', ...(extras ? { extra_permissions: extras } : {}) },
});
const device = { host_id: 'h9', name: 'johns-mac', os: 'darwin', os_version: '15.1', link_id: 'l1', link_name: 'staff', enrolled_at: new Date().toISOString() };
const link = (over: Record<string, unknown> = {}) => ({
  id: 'l1', name: 'staff', display_name: 'Acme GmbH', zone_id: 'z1', zone_name: 'Default', tags: [{ key: 'rollout', value: 'staff' }],
  needs_approval: true, allow_probing: false, max_devices: 50, devices_enrolled: 3, waiting: 1, state: 'active',
  url: 'https://rollout.example/rollout/l/TOKEN', expires_at: new Date(Date.now() + 86_400_000).toISOString(), created_at: '', ...over,
});
const status = (over: Record<string, unknown> = {}) => ({ rollout: { available: true, base_url: 'https://rollout.example', separate_listener: false, ...over } });

function renderPage(locale?: 'de') {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const rootRoute = createRootRoute();
  const orgRoute = createRoute({ getParentRoute: () => rootRoute, path: '/o/$org' });
  const listRoute = createRoute({ getParentRoute: () => orgRoute, path: '/agents', component: AgentsPage });
  const router = createRouter({
    routeTree: rootRoute.addChildren([orgRoute.addChildren([listRoute])]),
    history: createMemoryHistory({ initialEntries: ['/o/acme/agents'] }),
  });
  const tree = (
    <QueryClientProvider client={qc}>
      <ConfirmProvider>
        <ToastProvider>
          <RouterProvider router={router} />
        </ToastProvider>
      </ConfirmProvider>
    </QueryClientProvider>
  );
  return render(locale ? <I18nProvider locale={locale}>{tree}</I18nProvider> : tree);
}

const base = (role: string, extras?: string[]) => ({
  'GET /api/v1/orgs/acme': org(role, extras),
  'GET /api/v1/orgs/acme/agents': { agents: [] },
  'GET /api/v1/orgs/acme/agents/tokens': { tokens: [] },
  'GET /api/v1/orgs/acme/rollout-devices': { devices: [device] },
  'GET /api/v1/orgs/acme/rollout': status(),
  'GET /api/v1/orgs/acme/rollout-links': { links: [link()] },
  'GET /api/v1/orgs/acme/zones': { zones: [{ id: 'z1', slug: 'default', name: 'Default' }] },
});

describe('Agents page rollout cards', () => {
  it('lets an operator approve and reject waiting devices', async () => {
    const user = userEvent.setup();
    const calls: string[] = [];
    mockApi({
      ...base('operator'),
      'POST /api/v1/orgs/acme/rollout-devices/h9/approve': (req: MockRequest) => (calls.push(req.path), { device }),
      'POST /api/v1/orgs/acme/rollout-devices/h9/reject': (req: MockRequest) => (calls.push(req.path), { device }),
    });
    renderPage();
    const card = await screen.findByRole('region', { name: 'Waiting for approval' });
    expect(await within(card).findByText('johns-mac')).toBeInTheDocument();
    expect(within(card).getByText('darwin 15.1')).toBeInTheDocument();
    await user.click(within(card).getByRole('button', { name: /Approve/ }));
    await waitFor(() => expect(calls).toEqual(['/api/v1/orgs/acme/rollout-devices/h9/approve']));
    await user.click(within(card).getByRole('button', { name: /Reject/ }));
    expect(await acceptConfirm(user)).toMatch(/Reject johns-mac\?/);
    await waitFor(() => expect(calls).toHaveLength(2));
    expect(calls[1]).toBe('/api/v1/orgs/acme/rollout-devices/h9/reject');
  });

  it('shows the waiting list to a viewer holding the extra permission, and the links to nobody below hosts.write', async () => {
    mockApi(base('viewer', ['devices.approve']));
    renderPage();
    expect(await screen.findByRole('region', { name: 'Waiting for approval' })).toBeInTheDocument();
    expect(screen.queryByRole('region', { name: 'Rollout links' })).not.toBeInTheDocument();
  });

  it('shows neither card to a plain viewer', async () => {
    mockApi(base('viewer'));
    renderPage();
    expect(await screen.findByText('No agents enrolled yet.')).toBeInTheDocument();
    expect(screen.queryByRole('region', { name: 'Waiting for approval' })).not.toBeInTheDocument();
    expect(screen.queryByRole('region', { name: 'Rollout links' })).not.toBeInTheDocument();
  });

  it('lists links with their counts, copies and revokes them, and says where the pages are served', async () => {
    const user = userEvent.setup();
    const revoked: string[] = [];
    mockApi({
      ...base('operator'),
      'POST /api/v1/orgs/acme/rollout-links/l1/revoke': (req: MockRequest) => (revoked.push(req.path), { link: link({ state: 'revoked' }) }),
    });
    renderPage();
    const card = await screen.findByRole('region', { name: 'Rollout links' });
    expect(await within(card).findByText('3 of 50 devices')).toBeInTheDocument();
    expect(within(card).getByText('1 waiting')).toBeInTheDocument();
    expect(within(card).getByText(/served on the address of this web interface/)).toBeInTheDocument();
    await user.click(within(card).getByRole('button', { name: 'Copy link: staff' }));
    expect(copyText).toHaveBeenCalledWith('https://rollout.example/rollout/l/TOKEN');
    await user.click(within(card).getByRole('button', { name: 'Revoke' }));
    expect(await acceptConfirm(user)).toMatch(/Revoke the rollout link staff\?/);
    await waitFor(() => expect(revoked).toHaveLength(1));
  });

  it('says why links cannot be created while rollout is unavailable', async () => {
    mockApi({ ...base('operator'), 'GET /api/v1/orgs/acme/rollout': status({ available: false, reason: 'not_https' }) });
    renderPage();
    expect(await screen.findByText(/Rollout links need an https address/)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /New rollout link/ })).toBeDisabled();
  });

  it('creates a link with approval on and probing off by default, then shows its URL', async () => {
    const user = userEvent.setup();
    const posted: unknown[] = [];
    mockApi({
      ...base('operator'),
      'POST /api/v1/orgs/acme/rollout-links': (req: MockRequest) => (posted.push(req.body), { link: link({ name: 'sales' }) }),
    });
    renderPage();
    await user.click(await screen.findByRole('button', { name: /New rollout link/ }));
    const dialog = await screen.findByRole('dialog', { name: 'New rollout link' });
    expect(within(dialog).getByLabelText('Name shown on the page')).toHaveValue('Acme GmbH');
    await user.type(within(dialog).getByLabelText('Name'), 'sales');
    await user.click(within(dialog).getByRole('button', { name: 'Create link' }));
    await waitFor(() => expect(posted).toHaveLength(1));
    expect(posted[0]).toMatchObject({ name: 'sales', display_name: 'Acme GmbH', zone_id: 'z1', needs_approval: true, allow_probing: false, max_devices: 50 });
    expect(posted[0]).not.toHaveProperty('tags');
    expect(await screen.findByText('https://rollout.example/rollout/l/TOKEN')).toBeInTheDocument();
  });

  it('refuses malformed tags before sending', async () => {
    const user = userEvent.setup();
    const posted: unknown[] = [];
    mockApi({ ...base('operator'), 'POST /api/v1/orgs/acme/rollout-links': (req: MockRequest) => (posted.push(req.body), { link: link() }) });
    renderPage();
    await user.click(await screen.findByRole('button', { name: /New rollout link/ }));
    const dialog = await screen.findByRole('dialog', { name: 'New rollout link' });
    await user.type(within(dialog).getByLabelText('Name'), 'sales');
    await user.type(within(dialog).getByLabelText('Tags (optional)'), 'team');
    await user.click(within(dialog).getByRole('button', { name: 'Create link' }));
    expect(await within(dialog).findByText(/Write tags as key=value/)).toBeInTheDocument();
    expect(posted).toHaveLength(0);
  });

  it('speaks German', async () => {
    mockApi(base('operator'));
    renderPage('de');
    expect(await screen.findByRole('region', { name: 'Warten auf Freigabe' })).toBeInTheDocument();
    expect(await screen.findByRole('region', { name: 'Rollout-Links' })).toBeInTheDocument();
  });
});

describe('Rollout links before the signed installer ships', () => {
  it('says links become available with the signed installer', async () => {
    mockApi({ ...base('operator'), 'GET /api/v1/orgs/acme/rollout': status({ available: false, reason: 'no_installer' }), 'GET /api/v1/orgs/acme/rollout-links': { links: [] } });
    renderPage();
    expect(await screen.findByText(/become available once the signed installer/)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /New rollout link/ })).toBeDisabled();
  });
});

describe('Rollout links copy', () => {
  it('offers the link to copy only while it works', async () => {
    mockApi({
      ...base('operator'),
      'GET /api/v1/orgs/acme/rollout-links': {
        links: [link(), link({ id: 'l2', name: 'old', state: 'expired' }), link({ id: 'l3', name: 'done', state: 'full' })],
      },
    });
    renderPage();
    expect(await screen.findByRole('button', { name: 'Copy link: staff' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Copy link: old' })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Copy link: done' })).not.toBeInTheDocument();
  });
});
