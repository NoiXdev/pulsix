import { describe, expect, it } from 'vitest';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { renderRoutes } from '../../test/renderRoutes.tsx';
import { acceptConfirm, declineConfirm } from '../../test/confirmDialog.ts';
import { pickOption } from '../../test/pickOption.ts';
import { StatusPagesPage } from './StatusPagesPage.tsx';
import { StatusPageEditor } from './StatusPageEditor.tsx';

// Edits on an existing status page: changing a component, the section
// headings, and the page's own settings, with the failures each one shows.

const org = (role: string) => ({ org: { id: 'o', name: 'Acme', slug: 'acme', role, created_at: '' } });
const page = (over: Record<string, unknown> = {}) => ({
  id: 'p1', slug: 'acme', name: 'Acme services', description: '', published: false, language: 'en', timezone: 'UTC',
  url: 'https://pulsix.example/status/acme', component_count: 3, created_at: '', updated_at: '2026-12-01T10:00:00Z', ...over,
});
const address = { available: true, mode: 'path' };
const components = [
  { id: 'c1', page_id: 'p1', display_name: 'Website', description: '', position: 0, target: { kind: 'host', host_id: 'h1', host_name: 'web-1' } },
  { id: 'c2', page_id: 'p1', section_id: 's1', display_name: 'Database', description: 'Primary', position: 1, target: { kind: 'check', host_id: 'h2', host_name: 'db-1', check_key: 'postgres', item: 'main' } },
  { id: 'c3', page_id: 'p1', display_name: 'Edge', description: '', position: 2, target: { kind: 'group', group_id: 'g-gone', group_name: 'Old edge' } },
];
const sections = [
  { id: 's1', title: 'Data', position: 0 },
  { id: 's2', title: 'Web', position: 1 },
];
const check = (key: string, items: string[]) => ({
  key, plugin: key, definition_id: `d-${key}`, enabled: true, interval_seconds: 30, origin: 'seed', params: {}, source: 'org',
  values: items.map((item) => ({ item })),
});
const failure = (status: number, detail: string) => new Response(JSON.stringify({ detail }), { status, headers: { 'Content-Type': 'application/json' } });

const routes = [
  { path: '/status-pages', component: StatusPagesPage },
  { path: '/status-pages/$id', component: StatusPageEditor },
];

function editorApi(role: string, extra: Record<string, unknown> = {}) {
  return {
    'GET /api/v1/orgs/acme': org(role),
    'GET /api/v1/orgs/acme/status-pages/p1': { page: page(), address },
    'GET /api/v1/orgs/acme/status-pages/p1/sections': { sections },
    'GET /api/v1/orgs/acme/status-pages/p1/components': { components },
    'GET /api/v1/orgs/acme/status-pages/p1/preview': { overall: 'operational', components: [] },
    'GET /api/v1/orgs/acme/hosts': { hosts: [{ id: 'h2', name: 'db-1', kind: 'server' }], next_cursor: '' },
    'GET /api/v1/orgs/acme/monitoring-groups': { groups: [{ id: 'g1', name: 'Edge servers' }] },
    'GET /api/v1/orgs/acme/hosts/h2/checks': { host_id: 'h2', monitored: true, checks: [check('postgres', ['main', 'replica', '']), check('cpu', [])] },
    ...extra,
  };
}

async function editComponent(user: ReturnType<typeof userEvent.setup>, index: number) {
  const list = await screen.findByRole('list', { name: 'Components' });
  await within(list).findByText('Edge');
  await user.click(within(list).getAllByRole('button', { name: 'Edit' })[index]);
  return screen.findByRole('dialog', { name: 'Edit component' });
}

describe('Status page editor: a component', () => {
  it('edits a check component: its saved check and item stay chosen, another item saves through PUT', async () => {
    const user = userEvent.setup();
    let put: unknown;
    mockApi(editorApi('operator', {
      'PUT /api/v1/orgs/acme/status-pages/p1/components/c2': (req: MockRequest) => ((put = req.body), { component: components[1] }),
    }));
    renderRoutes(routes, '/o/acme/status-pages/p1');
    const dialog = await editComponent(user, 1);
    expect(within(dialog).getByLabelText('Display name')).toHaveValue('Database');
    expect(within(dialog).getByLabelText('Description (optional)')).toHaveValue('Primary');
    await pickOption(within(dialog), 'Item', 'replica');
    await user.clear(within(dialog).getByLabelText('Description (optional)'));
    await user.type(within(dialog).getByLabelText('Description (optional)'), '  Replica  ');
    await user.click(within(dialog).getByRole('button', { name: 'Save' }));
    await waitFor(() =>
      expect(put).toEqual({
        display_name: 'Database', description: 'Replica', section_id: 's1',
        target: { kind: 'check', host_id: 'h2', check_key: 'postgres', item: 'replica' },
      }),
    );
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Edit component' })).not.toBeInTheDocument());
  });

  it('switching to another check clears the item, and a check without items offers no item field', async () => {
    const user = userEvent.setup();
    let put: unknown;
    mockApi(editorApi('operator', {
      'PUT /api/v1/orgs/acme/status-pages/p1/components/c2': (req: MockRequest) => ((put = req.body), { component: components[1] }),
    }));
    renderRoutes(routes, '/o/acme/status-pages/p1');
    const dialog = await editComponent(user, 1);
    await within(dialog).findByLabelText('Item');
    await pickOption(within(dialog), 'Check', 'cpu');
    expect(within(dialog).queryByLabelText('Item')).not.toBeInTheDocument();
    await user.click(within(dialog).getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(put).toMatchObject({ target: { kind: 'check', host_id: 'h2', check_key: 'cpu', item: '' } }));
  });

  it('keeps a group that is gone under its saved name and moves the component to a listed group', async () => {
    const user = userEvent.setup();
    let put: unknown;
    mockApi(editorApi('operator', {
      'PUT /api/v1/orgs/acme/status-pages/p1/components/c3': (req: MockRequest) => ((put = req.body), { component: components[2] }),
    }));
    renderRoutes(routes, '/o/acme/status-pages/p1');
    const dialog = await editComponent(user, 2);
    await user.click(within(dialog).getByLabelText('Monitoring group'));
    const listbox = document.getElementById(within(dialog).getByLabelText('Monitoring group').getAttribute('aria-controls') ?? '') as HTMLElement;
    expect(await within(listbox).findByRole('option', { name: 'Old edge' })).toBeInTheDocument();
    await user.click(await within(listbox).findByRole('option', { name: 'Edge servers' }));
    await user.click(within(dialog).getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(put).toEqual({ display_name: 'Edge', description: '', section_id: '', target: { kind: 'group', group_id: 'g1' } }));
  });

  it('turns a server component into a group component, which needs a group before it saves', async () => {
    const user = userEvent.setup();
    mockApi(editorApi('operator'));
    renderRoutes(routes, '/o/acme/status-pages/p1');
    const dialog = await editComponent(user, 0);
    expect(within(dialog).getByRole('button', { name: 'Save' })).toBeEnabled();
    await pickOption(within(dialog), 'Shows', 'A monitoring group');
    expect(within(dialog).queryByLabelText('Server')).not.toBeInTheDocument();
    expect(within(dialog).getByRole('button', { name: 'Save' })).toBeDisabled();
    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
  });

  it('shows the server\'s refusal and keeps the dialog open', async () => {
    const user = userEvent.setup();
    mockApi(editorApi('operator', {
      'PUT /api/v1/orgs/acme/status-pages/p1/components/c1': () => failure(409, 'display name already used on this page'),
    }));
    renderRoutes(routes, '/o/acme/status-pages/p1');
    const dialog = await editComponent(user, 0);
    await user.click(within(dialog).getByRole('button', { name: 'Save' }));
    expect(await within(dialog).findByRole('alert')).toHaveTextContent('display name already used on this page');
    expect(screen.getByRole('dialog', { name: 'Edit component' })).toBeInTheDocument();
  });
});

describe('Status page editor: sections', () => {
  it('renames a section', async () => {
    const user = userEvent.setup();
    let put: unknown;
    mockApi(editorApi('operator', {
      'PUT /api/v1/orgs/acme/status-pages/p1/sections/s2': (req: MockRequest) => ((put = req.body), { section: { id: 's2', title: 'Frontend', position: 1 } }),
    }));
    renderRoutes(routes, '/o/acme/status-pages/p1');
    await user.click((await screen.findAllByRole('button', { name: 'Rename' }))[1]);
    const input = screen.getByRole('textbox', { name: 'Rename' });
    await user.clear(input);
    await user.type(input, ' Frontend ');
    await user.click(within(input.closest('form') as HTMLElement).getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(put).toEqual({ title: 'Frontend' }));
    await waitFor(() => expect(screen.queryByRole('textbox', { name: 'Rename' })).not.toBeInTheDocument());
  });

  it('cancels a rename without saving and keeps the form open when the rename fails', async () => {
    const user = userEvent.setup();
    mockApi(editorApi('operator', {
      'PUT /api/v1/orgs/acme/status-pages/p1/sections/s1': () => failure(409, 'a section with this title exists'),
    }));
    renderRoutes(routes, '/o/acme/status-pages/p1');
    await user.click((await screen.findAllByRole('button', { name: 'Rename' }))[0]);
    const renameForm = () => screen.getByRole('textbox', { name: 'Rename' }).closest('form') as HTMLElement;
    await user.click(within(renameForm()).getByRole('button', { name: 'Cancel' }));
    expect(screen.queryByRole('textbox', { name: 'Rename' })).not.toBeInTheDocument();
    await user.click(screen.getAllByRole('button', { name: 'Rename' })[0]);
    await user.type(screen.getByRole('textbox', { name: 'Rename' }), '!');
    await user.click(within(renameForm()).getByRole('button', { name: 'Save' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('a section with this title exists');
    expect(screen.getByRole('textbox', { name: 'Rename' })).toHaveValue('Data!');
  });

  it('moves a section and deletes one after confirming', async () => {
    const user = userEvent.setup();
    const calls: unknown[] = [];
    mockApi(editorApi('operator', {
      'PUT /api/v1/orgs/acme/status-pages/p1/sections/order': (req: MockRequest) => (calls.push(req.body), { sections }),
      'DELETE /api/v1/orgs/acme/status-pages/p1/sections/s1': () => (calls.push('delete s1'), {}),
    }));
    renderRoutes(routes, '/o/acme/status-pages/p1');
    expect(await screen.findByRole('button', { name: 'Move Data up' })).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Move Web down' })).toBeDisabled();
    await user.click(screen.getByRole('button', { name: 'Move Web up' }));
    await waitFor(() => expect(calls).toEqual([{ ids: ['s2', 's1'] }]));
    await user.click(screen.getByRole('button', { name: 'Move Data down' }));
    await waitFor(() => expect(calls).toEqual([{ ids: ['s2', 's1'] }, { ids: ['s2', 's1'] }]));
    await user.click(screen.getAllByRole('button', { name: 'Delete' })[0]);
    expect(await acceptConfirm(user)).toBe('Delete the section Data? Its components stay on the page, without a section.');
    await waitFor(() => expect(calls).toContain('delete s1'));
  });

  it('says so when a page has no sections, and shows why a new one was refused', async () => {
    const user = userEvent.setup();
    mockApi(editorApi('operator', {
      'GET /api/v1/orgs/acme/status-pages/p1/sections': { sections: [] },
      'POST /api/v1/orgs/acme/status-pages/p1/sections': () => failure(400, 'title too long'),
    }));
    renderRoutes(routes, '/o/acme/status-pages/p1');
    expect(await screen.findByText('No sections. Components are listed without headings.')).toBeInTheDocument();
    await user.type(screen.getByLabelText('New section'), 'Web');
    await user.click(screen.getByRole('button', { name: 'Add section' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('title too long');
    expect(screen.getByLabelText('New section')).toHaveValue('Web');
  });
});

describe('Status page editor: the page itself', () => {
  it('shows why a page has no address and notes that a new address ends the old one', async () => {
    const user = userEvent.setup();
    mockApi(editorApi('operator', {
      'GET /api/v1/orgs/acme/status-pages/p1': { page: page({ url: '' }), address: { available: false, mode: 'path', reason: 'not_https' } },
    }));
    renderRoutes(routes, '/o/acme/status-pages/p1');
    expect(await screen.findByText(/once the address they are reached at is https/)).toBeInTheDocument();
    expect(screen.queryByRole('link', { name: /Open/ })).not.toBeInTheDocument();
    await user.type(screen.getByLabelText('Address'), '-new');
    expect(screen.getByText('Changing the address ends the old one at once, without a redirect.')).toBeInTheDocument();
  });

  it('saves edited settings and shows a refused save', async () => {
    const user = userEvent.setup();
    const bodies: unknown[] = [];
    let refuse = true;
    mockApi(editorApi('operator', {
      'PUT /api/v1/orgs/acme/status-pages/p1': (req: MockRequest) => {
        bodies.push(req.body);
        return refuse ? failure(409, 'address already taken') : { page: page(), address };
      },
    }));
    renderRoutes(routes, '/o/acme/status-pages/p1');
    await user.type(await screen.findByLabelText('Description'), 'All services');
    await user.clear(screen.getByLabelText('Time zone'));
    await user.type(screen.getByLabelText('Time zone'), ' Europe/Berlin ');
    await pickOption(screen, 'Default language', 'Deutsch');
    await user.click(screen.getByRole('button', { name: 'Save' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('address already taken');
    refuse = false;
    await user.click(screen.getByRole('button', { name: 'Save' }));
    expect(await screen.findByText('Status page saved')).toBeInTheDocument();
    expect(bodies[1]).toEqual({ name: 'Acme services', description: 'All services', slug: 'acme', language: 'de', timezone: 'Europe/Berlin', published: false });
  });

  it('deletes the page after confirming and returns to the list', async () => {
    const user = userEvent.setup();
    let deleted = false;
    mockApi(editorApi('operator', {
      'DELETE /api/v1/orgs/acme/status-pages/p1': () => ((deleted = true), {}),
      'GET /api/v1/orgs/acme/status-pages': { pages: [], address },
    }));
    const router = renderRoutes(routes, '/o/acme/status-pages/p1');
    await user.click(await screen.findByRole('button', { name: /Delete page/ }));
    expect(await acceptConfirm(user)).toContain('Delete the status page Acme services');
    await waitFor(() => expect(router.state.location.pathname).toBe('/o/acme/status-pages'));
    expect(deleted).toBe(true);
    expect(await screen.findByText('Status page deleted')).toBeInTheDocument();
  });

  it('stays on the page when the delete fails', async () => {
    const user = userEvent.setup();
    mockApi(editorApi('operator', {
      'DELETE /api/v1/orgs/acme/status-pages/p1': () => failure(500, 'internal error'),
    }));
    const router = renderRoutes(routes, '/o/acme/status-pages/p1');
    await user.click(await screen.findByRole('button', { name: /Delete page/ }));
    await acceptConfirm(user);
    expect(await screen.findByText('internal error')).toBeInTheDocument();
    expect(router.state.location.pathname).toBe('/o/acme/status-pages/p1');
  });

  it('keeps the page when the delete is not confirmed', async () => {
    const user = userEvent.setup();
    let deleted = false;
    mockApi(editorApi('operator', {
      'DELETE /api/v1/orgs/acme/status-pages/p1': () => ((deleted = true), {}),
    }));
    renderRoutes(routes, '/o/acme/status-pages/p1');
    await user.click(await screen.findByRole('button', { name: /Delete page/ }));
    await declineConfirm(user);
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Are you sure?' })).not.toBeInTheDocument());
    expect(deleted).toBe(false);
  });
});
