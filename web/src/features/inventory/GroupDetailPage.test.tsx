import { describe, expect, it } from 'vitest';
import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { ToastProvider } from '../../ui/toast.tsx';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { pickOption } from '../../test/pickOption.ts';
import { GroupDetailPage } from './GroupDetailPage.tsx';
import { validateGroupSearch } from './groupTabs.ts';
import { openFields } from './groupPageTestKit.tsx';
import { ConfirmProvider } from '../../ui/confirm.tsx';
import { acceptConfirm } from '../../test/confirmDialog.ts';

const SCHEMA = {
  fields: [
    { name: 'env', type: 'enum', options: ['prod', 'staging'], required: true },
    { name: 'db_password', type: 'secret' },
    { name: 'php_default', type: 'enum', options: ['8.3', '8.4'], default: '8.3', overridable: true },
    { name: 'domain', type: 'string', scope: 'host', required: true },
  ],
};

const GROUP = {
  group: {
    id: 'g1', name: 'webserver', description: '', parent_id: null, revision: 3, schema: SCHEMA,
    vars: { env: 'prod', db_password: { $secret: 'set' }, removed: 1 }, problems: [], orphaned: ['removed'],
    created_at: '', updated_at: '',
  },
};

const GROUPS = { groups: [{ id: 'g1', name: 'webserver', description: '', parent_id: null, members: 1, group_fields: 3, host_fields: 1, complete: true, revision: 3 }] };

const MEMBER = {
  group_id: 'g1', group_name: 'webserver', host_id: 'h1', host_name: 'web-01',
  vars: { domain: 'shop.acme.io' }, complete: true, problems: [], orphaned: [], revision: 7,
};

function renderAt(path: string) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const rootRoute = createRootRoute();
  const orgRoute = createRoute({ getParentRoute: () => rootRoute, path: '/o/$org' });
  const detail = createRoute({
    getParentRoute: () => orgRoute,
    path: '/groups/$id',
    validateSearch: validateGroupSearch,
    component: GroupDetailPage,
  });
  const list = createRoute({ getParentRoute: () => orgRoute, path: '/groups', component: () => <div>GROUPS</div> });
  const host = createRoute({ getParentRoute: () => orgRoute, path: '/hosts/$id', component: () => <div>HOST</div> });
  const router = createRouter({
    routeTree: rootRoute.addChildren([orgRoute.addChildren([detail, list, host])]),
    history: createMemoryHistory({ initialEntries: [path] }),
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

const ORG = { org: { id: 'o1', name: 'Acme', slug: 'acme', role: 'admin', created_at: '2026-01-01T00:00:00Z' } };

const base = {
  'GET /api/v1/orgs/acme': ORG,
  'GET /api/v1/orgs/acme/inventory/groups/g1': GROUP,
  'GET /api/v1/orgs/acme/inventory/groups': GROUPS,
  'GET /api/v1/orgs/acme/bastions': { bastions: [] },
  'GET /api/v1/orgs/acme/inventory/groups/g1/members': { members: [] },
  'GET /api/v1/orgs/acme/inventory/preview': { inventory: {}, connections: {}, warnings: [] },
};

/** Opens the header's Edit dialog (⋯ → Edit …), which holds the former
 * Settings tab. */
async function openSettings(user: ReturnType<typeof userEvent.setup>) {
  await user.click(await screen.findByRole('button', { name: 'More actions for webserver' }));
  await user.click(screen.getByRole('menuitem', { name: 'Edit …' }));
  return screen.findByRole('dialog', { name: 'Edit group' });
}

async function memberAction(user: ReturnType<typeof userEvent.setup>, host: string, item: string) {
  await user.click(await screen.findByRole('button', { name: `Actions for ${host}` }));
  await user.click(screen.getByRole('menuitem', { name: item }));
}

describe('GroupDetailPage', () => {
  it('renders the group values and keeps the schema builder in the fields dialog', async () => {
    const user = userEvent.setup();
    mockApi(base);
    renderAt('/o/acme/groups/g1');
    expect(await screen.findByLabelText('env')).toBeInTheDocument();
    expect(screen.getByText(/Values of removed fields are still stored/)).toBeInTheDocument();
    expect(screen.queryByRole('list', { name: 'Fields' })).not.toBeInTheDocument();
    const dialog = await openFields(user);
    expect(within(dialog).getByRole('list', { name: 'Fields' })).toBeInTheDocument();
  });

  it('saves group values with If-Match, a keep marker for the stored secret, and without orphans', async () => {
    const user = userEvent.setup();
    let seen: MockRequest | undefined;
    mockApi({
      ...base,
      'PUT /api/v1/orgs/acme/inventory/groups/g1/vars': (req: MockRequest) => {
        seen = req;
        return GROUP;
      },
    });
    renderAt('/o/acme/groups/g1');
    await screen.findByLabelText('env');
    await pickOption(screen, 'env', { value: 'staging' });
    await user.click(screen.getByRole('button', { name: 'Save values' }));
    await screen.findByText('Group values saved');
    expect(seen?.headers.get('If-Match')).toBe('"3"');
    expect(seen?.body).toEqual({ vars: { env: 'staging', db_password: { $secret: 'keep', from: 'db_password' } } });
  });

  it('shows the server problems of a rejected save at their fields', async () => {
    const user = userEvent.setup();
    mockApi({
      ...base,
      'PUT /api/v1/orgs/acme/inventory/groups/g1/vars': () =>
        new Response(JSON.stringify({ status: 422, errors: [{ location: 'body.vars.env', message: 'must be one of prod, staging' }] }), {
          status: 422, headers: { 'Content-Type': 'application/json' },
        }),
    });
    renderAt('/o/acme/groups/g1');
    await screen.findByLabelText('env');
    await pickOption(screen, 'env', { value: 'staging' });
    await user.click(screen.getByRole('button', { name: 'Save values' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('must be one of prod, staging');
  });

  it('offers a reload when the schema changed underneath', async () => {
    const user = userEvent.setup();
    mockApi({
      ...base,
      'PUT /api/v1/orgs/acme/inventory/groups/g1/schema': () =>
        new Response(JSON.stringify({ status: 412, detail: 'changed' }), { status: 412, headers: { 'Content-Type': 'application/json' } }),
    });
    renderAt('/o/acme/groups/g1');
    const dialog = await openFields(user);
    await user.click(within(dialog).getByRole('button', { name: 'Add field' }));
    await user.click(within(dialog).getByRole('button', { name: 'Save' }));
    expect(await within(dialog).findByText(/changed since you loaded it/)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Reload' })).toBeInTheDocument();
  });

  it('assigns a managed host through the generated form', async () => {
    const user = userEvent.setup();
    let put: MockRequest | undefined;
    mockApi({
      ...base,
      'GET /api/v1/orgs/acme/inventory/groups/g1/members': {
        members: [{ group_id: 'g1', group_name: 'webserver', host_id: 'h1', host_name: 'web-01', vars: {}, complete: false, problems: [{ path: 'domain', message: 'is required' }], orphaned: [], revision: 1 }],
      },
      'GET /api/v1/orgs/acme/hosts': {
        hosts: [
          { id: 'h1', name: 'web-01', zone_id: 'z', address: '', managed: true, monitored: false, facts: {}, created_at: '' },
          { id: 'h2', name: 'web-02', zone_id: 'z', address: '', managed: true, monitored: false, facts: {}, created_at: '' },
        ],
        next_cursor: '',
      },
      'PUT /api/v1/orgs/acme/inventory/groups/g1/members/h2': (req: MockRequest) => {
        put = req;
        return { member: { group_id: 'g1', group_name: 'webserver', host_id: 'h2', host_name: 'web-02', vars: {}, complete: true, problems: [], orphaned: [], revision: 1 } };
      },
    });
    renderAt('/o/acme/groups/g1');
    expect(await screen.findByText('1, 1 to fill in')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Assign host' }));
    const dialog = screen.getByRole('dialog');
    // Opened by hand, not through pickOption: pickOption's own click would
    // toggle this already-open combobox shut again (downshift's InputClick
    // flips isOpen unconditionally), so the row is clicked directly instead.
    await user.click(within(dialog).getByLabelText('Host'));
    expect(within(dialog).queryByRole('option', { name: 'web-01' })).not.toBeInTheDocument();
    await user.click(within(dialog).getByRole('option', { name: 'web-02' }));
    await user.type(within(dialog).getByLabelText('domain'), 'shop.acme.io');
    // The read-only group values below the form also have a php_default,
    // sharing that label with the editable override — pickOption's
    // getByLabelText needs exactly one match, so this one is opened and
    // picked directly instead. Its own dropdown only renders rows while
    // open, so there is no ambiguity with the other (closed) one.
    const phpOverride = within(dialog).getAllByLabelText('php_default')[0];
    await user.click(phpOverride);
    await user.click(within(dialog).getByRole('option', { name: '8.4' }));
    await user.click(within(dialog).getByRole('button', { name: 'Assign to webserver' }));
    await screen.findByText('Host assigned to webserver');
    expect(put?.body).toEqual({ vars: { domain: 'shop.acme.io', php_default: '8.4' } });
    expect(put?.headers.get('If-Match')).toBeNull();
  });

  it('reaches a managed host beyond the first page by searching', async () => {
    const user = userEvent.setup();
    const searches: string[] = [];
    let put: MockRequest | undefined;
    const host = (id: string, name: string) => ({ id, name, zone_id: 'z', address: '', managed: true, monitored: false, facts: {}, created_at: '' });
    mockApi({
      ...base,
      'GET /api/v1/orgs/acme/inventory/groups/g1/members': { members: [MEMBER] },
      'GET /api/v1/orgs/acme/hosts': (req: MockRequest) => {
        expect(req.search.get('managed')).toBe('true');
        const q = req.search.get('q') ?? '';
        searches.push(q);
        if (q === 'web-77') return { hosts: [host('h77', 'web-77')], next_cursor: '' };
        return { hosts: [host('h1', 'web-01'), host('h2', 'web-02')], next_cursor: 'page-2' };
      },
      'PUT /api/v1/orgs/acme/inventory/groups/g1/members/h77': (req: MockRequest) => {
        put = req;
        return { member: { ...MEMBER, host_id: 'h77', host_name: 'web-77' } };
      },
    });
    renderAt('/o/acme/groups/g1');
    await user.click(await screen.findByRole('button', { name: 'Assign host' }));
    const dialog = screen.getByRole('dialog');
    await user.click(within(dialog).getByLabelText('Host'));
    expect(await within(dialog).findByRole('option', { name: 'web-02' })).toBeInTheDocument();
    expect(within(dialog).getByText(/More managed hosts match/)).toBeInTheDocument();
    expect(within(dialog).queryByText(/already a member/)).not.toBeInTheDocument();

    // Typing into the search box blurs (and so closes) the Host combobox;
    // it is reopened once the narrowed list has loaded, rather than through
    // pickOption, which queries its options synchronously and would run
    // ahead of this fetch.
    await user.type(within(dialog).getByRole('searchbox', { name: 'Search managed hosts' }), 'web-77');
    await user.click(within(dialog).getByLabelText('Host'));
    await user.click(await within(dialog).findByRole('option', { name: 'web-77' }));
    expect(within(dialog).queryByText(/More managed hosts match/)).not.toBeInTheDocument();
    await user.type(within(dialog).getByLabelText('domain'), 'far.acme.io');
    await user.click(within(dialog).getByRole('button', { name: 'Assign to webserver' }));
    await screen.findByText('Host assigned to webserver');
    expect(searches).toContain('web-77');
    expect(put?.body).toEqual({ vars: { domain: 'far.acme.io' } });
  });

  it('says every managed host is a member only when no page holds another one', async () => {
    const user = userEvent.setup();
    const host = (id: string, name: string) => ({ id, name, zone_id: 'z', address: '', managed: true, monitored: false, facts: {}, created_at: '' });
    let pages: Record<string, { hosts: ReturnType<typeof host>[]; next_cursor: string }> = {
      '': { hosts: [host('h1', 'web-01')], next_cursor: 'page-2' },
      'page-2': { hosts: [host('h2', 'web-02')], next_cursor: '' },
    };
    mockApi({
      ...base,
      'GET /api/v1/orgs/acme/inventory/groups/g1/members': { members: [MEMBER] },
      'GET /api/v1/orgs/acme/hosts': (req: MockRequest) => pages[req.search.get('cursor') ?? ''],
    });
    const { unmount } = renderAt('/o/acme/groups/g1');
    await user.click(await screen.findByRole('button', { name: 'Assign host' }));
    let dialog = screen.getByRole('dialog');
    await user.click(within(dialog).getByLabelText('Host'));
    // The first page holds only the member; the second page is fetched for the next candidate.
    expect(await within(dialog).findByRole('option', { name: 'web-02' })).toBeInTheDocument();
    expect(within(dialog).queryByText(/already a member/)).not.toBeInTheDocument();
    unmount();

    pages = { '': { hosts: [host('h1', 'web-01')], next_cursor: '' } };
    renderAt('/o/acme/groups/g1');
    await user.click(await screen.findByRole('button', { name: 'Assign host' }));
    dialog = screen.getByRole('dialog');
    expect(await within(dialog).findByText('Every managed host is already a member.')).toBeInTheDocument();
  });

  it('renders the masked preview and its warnings', async () => {
    const user = userEvent.setup(); // installs a clipboard stub on navigator
    mockApi({
      ...base,
      'GET /api/v1/orgs/acme/inventory/preview': {
        inventory: { all: { children: ['webserver'] }, webserver: { vars: { db_password: '********' } } },
        connections: {},
        warnings: [{ host: 'web-03', message: 'groups dmz and edge set different jump hosts; dmz wins' }],
      },
    });
    renderAt('/o/acme/groups/g1?tab=inventory');
    expect(await screen.findByRole('region', { name: 'Inventory JSON' })).toHaveTextContent('"db_password": "********"');
    expect(screen.getByText(/dmz wins/)).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Copy' }));
    expect(await navigator.clipboard.readText()).toContain('"webserver"');
  });

  it('names the values of the preview an assistant wrote', async () => {
    mockApi({
      ...base,
      'GET /api/v1/orgs/acme/inventory/preview': {
        inventory: { all: { children: ['webserver'] }, webserver: { vars: { motd: { __ansible_unsafe: 'hi' } } } },
        connections: {},
        warnings: [],
        assistant_written: [{ group: 'webserver', key: 'motd' }, { group: 'webserver', host: 'web-01', key: 'note' }],
      },
    });
    renderAt('/o/acme/groups/g1?tab=inventory');
    expect(await screen.findByTestId('assistant-written')).toHaveTextContent(
      'Written by an assistant: webserver: motd, web-01: note — used as plain text until a person changes or accepts them',
    );
  });

  it('saves the settings dialog with the jump host and reports a refused delete', async () => {
    const user = userEvent.setup();
    let patched: MockRequest | undefined;
    mockApi({
      ...base,
      'GET /api/v1/orgs/acme/bastions': { bastions: [{ id: 'b1', name: 'bastion-fra', address: 'b.example', port: 22, username: 'ops' }] },
      'PATCH /api/v1/orgs/acme/inventory/groups/g1': (req: MockRequest) => {
        patched = req;
        return GROUP;
      },
      'DELETE /api/v1/orgs/acme/inventory/groups/g1': () =>
        new Response(JSON.stringify({ status: 409, detail: 'the group still has child groups; move or delete them first' }), {
          status: 409, headers: { 'Content-Type': 'application/json' },
        }),
    });
    renderAt('/o/acme/groups/g1');
    const dialog = await openSettings(user);
    await within(dialog).findByLabelText('Jump host');
    await pickOption(within(dialog), 'Jump host', { value: 'b1' });
    await user.click(within(dialog).getByRole('button', { name: 'Save' }));
    await screen.findByText('Group saved');
    expect(patched?.headers.get('If-Match')).toBe('"3"');
    expect(patched?.body).toEqual({ name: 'webserver', bastion_id: 'b1' });
    await user.click(screen.getByRole('button', { name: 'More actions for webserver' }));
    await user.click(screen.getByRole('menuitem', { name: 'Delete …' }));
    await acceptConfirm(user);
    expect(await screen.findByText(/still has child groups/)).toBeInTheDocument();
  });

  // v0.4g final fix round: POST /orgs/{org}/bastions is credentials.write
  // (admin, internal/api/sshconf_handlers.go), stricter than the
  // inventory.write this dialog's own save needs — an operator who could reach
  // this form would otherwise fill in BastionDialog only to have the server
  // refuse the create with a 403.
  it('offers no jump-host create row for an operator, only an admin', async () => {
    const user = userEvent.setup();
    mockApi({
      ...base,
      'GET /api/v1/orgs/acme': { org: { ...ORG.org, role: 'operator' } },
    });
    renderAt('/o/acme/groups/g1');
    const dialog = await openSettings(user);
    await user.click(await within(dialog).findByLabelText('Jump host'));
    expect(screen.queryByRole('option', { name: /New jump host/ })).not.toBeInTheDocument();
  });

  it('offers the jump-host create row for an admin', async () => {
    const user = userEvent.setup();
    mockApi(base);
    renderAt('/o/acme/groups/g1');
    const dialog = await openSettings(user);
    await user.click(await within(dialog).findByLabelText('Jump host'));
    expect(screen.getByRole('option', { name: /New jump host/ })).toBeInTheDocument();
  });

  // v0.4g Task 5: the Jump host picker's quick-create row. This belongs
  // with the rest of GroupSettingsDialog's own coverage above (there is no
  // separate GroupSettingsDialog.test.tsx — the component is exercised
  // entirely through GroupDetailPage's Edit dialog).
  it('creates a jump host from the picker and selects it, without losing the rest of the form', async () => {
    const user = userEvent.setup();
    // The new bastion has to come back from a refetch of the list too, not
    // just the POST response: creating it invalidates ['ssh', org], and the
    // Jump host picker's own options come from that query, not from
    // onCreated's id alone.
    const created: Record<string, unknown>[] = [];
    mockApi({
      ...base,
      'GET /api/v1/orgs/acme/credentials': { credentials: [{ id: 'c1', name: 'ops', kind: 'ssh_key' }] },
      'GET /api/v1/orgs/acme/bastions': () => ({ bastions: created }),
      'POST /api/v1/orgs/acme/bastions': () => {
        const bastion = { id: 'b9', name: 'edge-01', address: 'edge.example', port: 22, username: 'ops' };
        created.push(bastion);
        return { bastion };
      },
    });
    renderAt('/o/acme/groups/g1');
    const settings = await openSettings(user);
    await user.click(await within(settings).findByLabelText('Jump host'));
    // Typed before taking the create row: the point of the row is arriving
    // at the dialog with this already filled in, not retyping it.
    await user.keyboard('edge-01');
    await user.click(screen.getByRole('option', { name: /New jump host/ }));
    const dialog = await screen.findByRole('dialog', { name: 'Add jump host' });
    expect(within(dialog).getByLabelText('Name')).toHaveValue('edge-01');
    await user.type(within(dialog).getByLabelText('Address'), 'edge.example');
    await user.type(within(dialog).getByLabelText('Username'), 'ops');
    await user.click(within(dialog).getByRole('button', { name: 'Create jump host' }));
    expect(await within(settings).findByLabelText('Jump host')).toHaveValue('edge-01');
    // The rest of the settings form (still unsaved) kept what was already there.
    expect(within(settings).getByLabelText('Name')).toHaveValue('webserver');
  });

  it('opens the edit dialog prefilled and sends If-Match with the member revision on save', async () => {
    const user = userEvent.setup();
    let put: MockRequest | undefined;
    mockApi({
      ...base,
      'GET /api/v1/orgs/acme/inventory/groups/g1/members': { members: [MEMBER] },
      'PUT /api/v1/orgs/acme/inventory/groups/g1/members/h1': (req: MockRequest) => {
        put = req;
        return { member: { ...MEMBER, revision: 8 } };
      },
    });
    renderAt('/o/acme/groups/g1?tab=members');
    await memberAction(user, 'web-01', 'Edit values');
    const dialog = await screen.findByRole('dialog', { name: 'Values of web-01' });
    expect(within(dialog).getByLabelText('domain')).toHaveValue('shop.acme.io');
    await user.click(within(dialog).getByRole('button', { name: 'Save values' }));
    await screen.findByText('Values of web-01 saved');
    expect(put?.headers.get('If-Match')).toBe('"7"');
  });

  it.each([
    [412, { status: 412, detail: 'changed' }, 'These values changed since you opened them. Close the dialog, reload and try again.'],
    [422, { status: 422, errors: [{ location: 'body.vars.domain', message: 'must be a domain name' }] }, 'must be a domain name'],
    [500, { status: 500, detail: 'internal error' }, 'internal error'],
  ])('keeps the member values dialog open on a %s and says why', async (status, body, text) => {
    const user = userEvent.setup();
    mockApi({
      ...base,
      'GET /api/v1/orgs/acme/inventory/groups/g1/members': { members: [{ ...MEMBER, problems: [{ path: 'domain', message: 'stored value is not a domain' }] }] },
      'PUT /api/v1/orgs/acme/inventory/groups/g1/members/h1': () => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } }),
    });
    renderAt('/o/acme/groups/g1?tab=members');
    await memberAction(user, 'web-01', 'Edit values');
    const dialog = await screen.findByRole('dialog', { name: 'Values of web-01' });
    // The stored problems show when the dialog opens.
    expect(within(dialog).getByText('stored value is not a domain')).toBeInTheDocument();
    await user.click(within(dialog).getByRole('button', { name: 'Save values' }));
    expect(await within(dialog).findByText(text)).toBeInTheDocument();
    expect(screen.getByRole('dialog', { name: 'Values of web-01' })).toBeInTheDocument();
  });

  it('reports a failed member removal instead of rejecting silently', async () => {
    const user = userEvent.setup();
    mockApi({
      ...base,
      'GET /api/v1/orgs/acme/inventory/groups/g1/members': { members: [MEMBER] },
      'DELETE /api/v1/orgs/acme/inventory/groups/g1/members/h1': () =>
        new Response(JSON.stringify({ detail: 'host no longer exists' }), { status: 404 }),
    });
    renderAt('/o/acme/groups/g1?tab=members');
    await memberAction(user, 'web-01', 'Remove from group…');
    await acceptConfirm(user);

    const toast = await screen.findByRole('status');
    expect(toast).toHaveTextContent('host no longer exists');
  });
});
