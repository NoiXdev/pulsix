import { describe, expect, it, vi } from 'vitest';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { renderRoutes } from '../../test/renderRoutes.tsx';
import { acceptConfirm } from '../../test/confirmDialog.ts';
import { pickOption } from '../../test/pickOption.ts';
import { StatusPagesPage } from './StatusPagesPage.tsx';
import { StatusPageEditor } from './StatusPageEditor.tsx';

vi.mock('../../lib/clipboard.ts', () => ({ copyText: vi.fn(async () => true) }));
import { copyText } from '../../lib/clipboard.ts';

const org = (role: string) => ({ org: { id: 'o', name: 'Acme', slug: 'acme', role, created_at: '' } });
const page = (over: Record<string, unknown> = {}) => ({
  id: 'p1', slug: 'acme', name: 'Acme services', description: '', published: false, language: 'en', timezone: 'UTC',
  url: 'https://pulsix.example/status/acme', component_count: 2, created_at: '', updated_at: '2026-12-01T10:00:00Z', ...over,
});
const address = { available: true, mode: 'path' };
const components = [
  { id: 'c1', page_id: 'p1', display_name: 'Website', description: '', position: 0, target: { kind: 'host', host_id: 'h1', host_name: 'web-1' } },
  { id: 'c2', page_id: 'p1', section_id: 's1', display_name: 'Database', description: '', position: 1, target: { kind: 'check', host_id: 'h2', host_name: 'db-1', check_key: 'postgres', item: 'main' } },
];

const routes = [
  { path: '/status-pages', component: StatusPagesPage },
  { path: '/status-pages/$id', component: StatusPageEditor },
];

function editorApi(role: string, extra: Record<string, unknown> = {}) {
  return {
    'GET /api/v1/orgs/acme': org(role),
    'GET /api/v1/orgs/acme/status-pages/p1': { page: page(), address },
    'GET /api/v1/orgs/acme/status-pages/p1/sections': { sections: [{ id: 's1', title: 'Data', position: 0 }] },
    'GET /api/v1/orgs/acme/status-pages/p1/components': { components },
    'GET /api/v1/orgs/acme/status-pages/p1/preview': {
      overall: 'degraded',
      components: [
        { id: 'c1', state: 'operational' },
        { id: 'c2', state: 'degraded' },
      ],
    },
    ...extra,
  };
}

describe('Status pages list', () => {
  it('lists pages with their state and address and copies the address', async () => {
    const user = userEvent.setup();
    mockApi({
      'GET /api/v1/orgs/acme': org('viewer'),
      'GET /api/v1/orgs/acme/status-pages': { pages: [page(), page({ id: 'p2', name: 'Beta', published: true, url: 'https://pulsix.example/status/beta', component_count: 1 })], address },
    });
    renderRoutes(routes, '/o/acme/status-pages');
    expect(await screen.findByRole('link', { name: 'Acme services' })).toBeInTheDocument();
    expect(screen.getByText('Not published')).toBeInTheDocument();
    expect(screen.getByText('Published')).toBeInTheDocument();
    expect(screen.getByText('1 component')).toBeInTheDocument();
    // A viewer creates nothing.
    expect(screen.queryByRole('button', { name: /New status page/ })).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Copy address: Beta' }));
    expect(copyText).toHaveBeenCalledWith('https://pulsix.example/status/beta');
  });

  it('says why pages have no address', async () => {
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/status-pages': { pages: [], address: { available: false, mode: 'path', reason: 'not_https' } },
    });
    renderRoutes(routes, '/o/acme/status-pages');
    expect(await screen.findByText(/once the address they are reached at is https/)).toBeInTheDocument();
    expect(screen.getByText('No status pages yet.')).toBeInTheDocument();
  });

  it('creates a page with a suggested address and opens its editor', async () => {
    const user = userEvent.setup();
    let posted: unknown;
    mockApi({
      ...editorApi('operator'),
      'GET /api/v1/orgs/acme/status-pages': { pages: [], address },
      'POST /api/v1/orgs/acme/status-pages': (req: MockRequest) => ((posted = req.body), { page: page(), address }),
    });
    const router = renderRoutes(routes, '/o/acme/status-pages');
    await user.click(await screen.findByRole('button', { name: /New status page/ }));
    const dialog = await screen.findByRole('dialog', { name: 'New status page' });
    await user.type(within(dialog).getByLabelText('Name'), 'Acme GmbH');
    expect(within(dialog).getByLabelText('Address')).toHaveValue('acme-gmbh');
    await user.clear(within(dialog).getByLabelText('Time zone'));
    await user.type(within(dialog).getByLabelText('Time zone'), 'Europe/Berlin');
    await pickOption(within(dialog), 'Default language', 'Deutsch');
    await user.click(within(dialog).getByRole('button', { name: 'Create page' }));
    await waitFor(() => expect(router.state.location.pathname).toBe('/o/acme/status-pages/p1'));
    expect(posted).toEqual({ name: 'Acme GmbH', slug: 'acme-gmbh', language: 'de', timezone: 'Europe/Berlin' });
  });

  it('reads German', async () => {
    mockApi({
      'GET /api/v1/orgs/acme': org('viewer'),
      'GET /api/v1/orgs/acme/status-pages': { pages: [page()], address },
    });
    renderRoutes(routes, '/o/acme/status-pages', undefined, 'de');
    expect(await screen.findByRole('heading', { name: 'Statusseiten' })).toBeInTheDocument();
    expect(await screen.findByText('Nicht veröffentlicht')).toBeInTheDocument();
    expect(screen.getByText('2 Komponenten')).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'Vorfälle' })).toBeInTheDocument();
  });
});

describe('Status page editor', () => {
  it('shows each component with its target, section and previewed state', async () => {
    mockApi(editorApi('viewer'));
    renderRoutes(routes, '/o/acme/status-pages/p1');
    const list = await screen.findByRole('list', { name: 'Components' });
    expect(await within(list).findByText('Website')).toBeInTheDocument();
    expect(within(list).getByText(/Check postgres \(main\) on db-1/)).toBeInTheDocument();
    expect(await within(list).findByText('Degraded performance')).toBeInTheDocument();
    expect(within(list).getByText('Operational')).toBeInTheDocument();
    expect(screen.getByText('The page would show')).toBeInTheDocument();
    // Read-only for a viewer.
    expect(screen.queryByRole('button', { name: 'Save' })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Add component/ })).not.toBeInTheDocument();
  });

  it('publishes the page', async () => {
    const user = userEvent.setup();
    let put: unknown;
    mockApi(editorApi('operator', {
      'PUT /api/v1/orgs/acme/status-pages/p1': (req: MockRequest) => ((put = req.body), { page: page({ published: true }), address }),
    }));
    renderRoutes(routes, '/o/acme/status-pages/p1');
    await user.click(await screen.findByRole('switch', { name: 'Published' }));
    await user.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(put).toMatchObject({ name: 'Acme services', slug: 'acme', published: true, language: 'en', timezone: 'UTC' }));
  });

  it('moves a component and removes one', async () => {
    const user = userEvent.setup();
    const calls: { method: string; body: unknown }[] = [];
    mockApi(editorApi('operator', {
      'PUT /api/v1/orgs/acme/status-pages/p1/components/order': (req: MockRequest) => (calls.push({ method: 'order', body: req.body }), { components }),
      'DELETE /api/v1/orgs/acme/status-pages/p1/components/c2': () => (calls.push({ method: 'delete', body: null }), {}),
    }));
    renderRoutes(routes, '/o/acme/status-pages/p1');
    await user.click(await screen.findByRole('button', { name: 'Move Website down' }));
    await waitFor(() => expect(calls[0]).toEqual({ method: 'order', body: { ids: ['c2', 'c1'] } }));
    expect(screen.getByRole('button', { name: 'Move Website up' })).toBeDisabled();
    const list = screen.getByRole('list', { name: 'Components' });
    await user.click(within(list).getAllByRole('button', { name: 'Remove' })[1]);
    expect(await acceptConfirm(user)).toBe('Remove Database from the page?');
    await waitFor(() => expect(calls[1]).toEqual({ method: 'delete', body: null }));
  });

  it('adds a server component, listing servers only', async () => {
    const user = userEvent.setup();
    let posted: unknown;
    mockApi(editorApi('operator', {
      'GET /api/v1/orgs/acme/hosts': {
        hosts: [
          { id: 'h1', name: 'web-1', kind: 'server' },
          { id: 'h9', name: 'laptop-1', kind: 'client' },
        ],
        next_cursor: '',
      },
      'POST /api/v1/orgs/acme/status-pages/p1/components': (req: MockRequest) => ((posted = req.body), { component: components[0] }),
    }));
    renderRoutes(routes, '/o/acme/status-pages/p1');
    await user.click(await screen.findByRole('button', { name: /Add component/ }));
    const dialog = await screen.findByRole('dialog', { name: 'Add component' });
    await user.type(within(dialog).getByLabelText('Display name'), 'Shop');
    // Only servers are offered: a client device cannot be shown.
    await user.click(within(dialog).getByLabelText('Server'));
    const listbox = document.getElementById(within(dialog).getByLabelText('Server').getAttribute('aria-controls') ?? '') as HTMLElement;
    await within(listbox).findByRole('option', { name: 'web-1' });
    expect(within(listbox).queryByRole('option', { name: 'laptop-1' })).not.toBeInTheDocument();
    await user.click(within(listbox).getByRole('option', { name: 'web-1' }));
    await pickOption(within(dialog), 'Section', 'Data');
    await user.click(within(dialog).getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(posted).toEqual({ display_name: 'Shop', description: '', section_id: 's1', target: { kind: 'host', host_id: 'h1' } }));
  });

  it('adds a section', async () => {
    const user = userEvent.setup();
    let posted: unknown;
    mockApi(editorApi('operator', {
      'POST /api/v1/orgs/acme/status-pages/p1/sections': (req: MockRequest) => ((posted = req.body), { section: { id: 's2', title: 'Web', position: 1 } }),
    }));
    renderRoutes(routes, '/o/acme/status-pages/p1');
    await user.type(await screen.findByLabelText('New section'), 'Web');
    await user.click(screen.getByRole('button', { name: 'Add section' }));
    await waitFor(() => expect(posted).toEqual({ title: 'Web' }));
  });
});
