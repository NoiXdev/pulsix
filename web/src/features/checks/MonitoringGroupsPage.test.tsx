import { describe, expect, it } from 'vitest';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { ToastProvider } from '../../ui/toast.tsx';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { MonitoringGroupsPage } from './MonitoringGroupsPage.tsx';
import { clippedElements } from '../../test/clipped.ts';
import { ConfirmProvider } from '../../ui/confirm.tsx';
import { acceptConfirm } from '../../test/confirmDialog.ts';

const org = (role: string) => ({ org: { id: 'o', name: 'Acme', slug: 'acme', role, created_at: '' } });

const group = (over: Record<string, unknown> = {}) => ({
  id: 'g1', name: 'Web tier', selector: 'role=web', priority: 10, created_at: '', updated_at: '', depth: 1, path: [], member_count: 2, direct_count: 2, ...over,
});

// The hosts of g1 (backlog 4.1): web-1 via the selector, web-2 excluded,
// db-1 added and not monitored.
const members = () => ({
  count: 2,
  hosts: [
    { id: 'h3', name: 'db-1', monitored: false, source: 'added' },
    { id: 'h1', name: 'web-1', monitored: true, source: 'selector' },
    { id: 'h2', name: 'web-2', monitored: true, source: 'excluded' },
  ],
});

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const rootRoute = createRootRoute();
  const orgRoute = createRoute({ getParentRoute: () => rootRoute, path: '/o/$org' });
  const checksRoute = createRoute({ getParentRoute: () => orgRoute, path: '/checks' });
  const indexRoute = createRoute({ getParentRoute: () => checksRoute, path: '/', component: () => <div>CHECKS VIEW</div> });
  const groupsRoute = createRoute({ getParentRoute: () => checksRoute, path: '/monitoring-groups', component: MonitoringGroupsPage });
  const router = createRouter({
    routeTree: rootRoute.addChildren([orgRoute.addChildren([checksRoute.addChildren([indexRoute, groupsRoute])])]),
    history: createMemoryHistory({ initialEntries: ['/o/acme/checks/monitoring-groups'] }),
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

describe('MonitoringGroupsPage', () => {
  it('lists groups with their selector and priority', async () => {
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [group(), group({ id: 'g2', name: 'Databases', selector: 'role=db', priority: 20 })] },
    });
    renderPage();

    expect(await screen.findByText('Web tier')).toBeInTheDocument();
    expect(screen.getByText('role=db')).toBeInTheDocument();
    expect(screen.getByText('20')).toBeInTheDocument();
  });

  it('names a group without a selector as manual members only', async () => {
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [group({ selector: '' })] },
    });
    renderPage();
    expect(await screen.findByText('Manual members only')).toBeInTheDocument();
  });

  it('shows a viewer the groups and their hosts but no write affordances', async () => {
    const user = userEvent.setup();
    mockApi({
      'GET /api/v1/orgs/acme': org('viewer'),
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [group()] },
      'GET /api/v1/orgs/acme/monitoring-groups/g1/members': members(),
    });
    renderPage();

    expect(await screen.findByText('Web tier')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'New group' })).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Actions for Web tier' }));
    expect(screen.getAllByRole('menuitem').map((el) => el.textContent)).toEqual(['Hosts']);
    await user.click(screen.getByRole('menuitem', { name: 'Hosts' }));
    const dialog = await screen.findByRole('dialog', { name: 'Hosts of Web tier' });
    expect(await within(dialog).findByText('web-1')).toBeInTheDocument();
    expect(within(dialog).queryByRole('button', { name: /^(Add|Exclude|Remove|Include again)/ })).not.toBeInTheDocument();
  });

  it('rows are not links', async () => {
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [group()] },
    });
    const { container } = renderPage();
    await screen.findByRole('button', { name: 'Actions for Web tier' });
    expect(container.querySelectorAll('[data-list-row]')).toHaveLength(1);
    expect(container.querySelector('[data-list-row] > a')).toBeNull();
  });

  it('no clipped cards', async () => {
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [group()] },
    });
    const { container } = renderPage();
    await screen.findByRole('button', { name: 'Actions for Web tier' });
    expect(clippedElements(container)).toEqual([]);
  });

  it('previews the match count once the typing settles, and never for an empty selector', async () => {
    const user = userEvent.setup();
    let previews = 0;
    let lastSelector: string | undefined;
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'POST /api/v1/orgs/acme/monitoring-groups/preview': (req: MockRequest) => {
        previews += 1;
        lastSelector = (req.body as { selector: string }).selector;
        return { count: 2, hosts: [{ id: 'h1', name: 'web-1', monitored: true }, { id: 'h2', name: 'web-2', monitored: false }] };
      },
    });
    renderPage();

    await user.click(await screen.findByRole('button', { name: 'New group' }));
    // An empty selector is not a question worth asking the server.
    expect(previews).toBe(0);

    await user.type(screen.getByLabelText('Selector'), 'role=web');
    expect(await screen.findByText('Matches 2 hosts')).toBeInTheDocument();
    expect(screen.getByText('web-1')).toBeInTheDocument();
    // A matched host that is not monitored would never actually run the checks.
    expect(screen.getByText('web-2 (not monitored)')).toBeInTheDocument();
    // One request for eight keystrokes: the route expands the selector
    // across the whole host table.
    expect(previews).toBe(1);
    expect(lastSelector).toBe('role=web');

    // And clearing the field again asks nothing either — the guard has to
    // hold on the debounced setter, not only on the first render's
    // initialiser (review finding 4).
    await user.clear(screen.getByLabelText('Selector'));
    expect(await screen.findByText('Type a selector to see which hosts it matches.')).toBeInTheDocument();
    expect(previews).toBe(1);
  });

  it('explains the selector grammar, host.kind included, as the field\'s description', async () => {
    const user = userEvent.setup();
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
    });
    renderPage();
    await user.click(await screen.findByRole('button', { name: 'New group' }));
    const field = screen.getByLabelText('Selector');
    expect(field).toHaveAccessibleDescription(/key in \(a, b\)/);
    expect(field).toHaveAccessibleDescription(/host\.kind = client/);
    // The example is a selector the server accepts, not a comma list.
    expect(field).toHaveAttribute('placeholder', 'role = web and host.kind = server');
  });

  it('says so visibly when a selector matches no host', async () => {
    const user = userEvent.setup();
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'POST /api/v1/orgs/acme/monitoring-groups/preview': { count: 0, hosts: [] },
    });
    renderPage();

    await user.click(await screen.findByRole('button', { name: 'New group' }));
    await user.type(screen.getByLabelText('Selector'), 'role=nope');

    const empty = await screen.findByText('No host matches this selector');
    expect(empty).toHaveAttribute('data-no-match', 'true');
  });

  it('reports an unparseable selector with the server’s own message', async () => {
    const user = userEvent.setup();
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'POST /api/v1/orgs/acme/monitoring-groups/preview': () =>
        new Response(JSON.stringify({ detail: 'invalid input: selector: term 2: expected key=value, got "=="' }), {
          status: 400,
          headers: { 'Content-Type': 'application/problem+json' },
        }),
    });
    renderPage();

    await user.click(await screen.findByRole('button', { name: 'New group' }));
    await user.type(screen.getByLabelText('Selector'), 'role=web,==');

    expect(await screen.findByRole('alert')).toHaveTextContent('invalid input: selector: term 2: expected key=value, got "=="');
  });

  it('edits and deletes from the row menu', async () => {
    const user = userEvent.setup();
    let deleted = 0;
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [group()] },
      'POST /api/v1/orgs/acme/monitoring-groups/preview': { count: 1, hosts: [{ id: 'h1', name: 'web-1', monitored: true }] },
      'DELETE /api/v1/orgs/acme/monitoring-groups/g1': () => {
        deleted += 1;
        return {};
      },
    });
    renderPage();

    await user.click(await screen.findByRole('button', { name: 'Actions for Web tier' }));
    expect(screen.getAllByRole('menuitem').map((el) => el.textContent)).toEqual(['Edit', 'Hosts', 'Delete…']);
    await user.click(screen.getByRole('menuitem', { name: 'Edit' }));
    expect(await screen.findByRole('dialog', { name: 'Edit Web tier' })).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Cancel' }));

    await user.click(screen.getByRole('button', { name: 'Actions for Web tier' }));
    await user.click(screen.getByRole('menuitem', { name: 'Delete…' }));
    await acceptConfirm(user);
    await waitFor(() => expect(deleted).toBe(1));
  });

  it('edits a group, previewing the selector it already has', async () => {
    const user = userEvent.setup();
    let put: unknown;
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [group()] },
      'POST /api/v1/orgs/acme/monitoring-groups/preview': { count: 1, hosts: [{ id: 'h1', name: 'web-1', monitored: true }] },
      'PUT /api/v1/orgs/acme/monitoring-groups/g1': (req: MockRequest) => {
        put = req.body;
        return { group: group({ priority: 30 }) };
      },
    });
    renderPage();

    await user.click(await screen.findByRole('button', { name: 'Actions for Web tier' }));
    await user.click(screen.getByRole('menuitem', { name: 'Edit' }));
    // A saved selector is worth resolving straight away: the operator is
    // about to change it and needs to see what it matches now.
    expect(await screen.findByText('1 member (1 by selector, 0 added, 0 excluded)')).toBeInTheDocument();
    await user.clear(screen.getByLabelText('Priority'));
    await user.type(screen.getByLabelText('Priority'), '30');
    await user.click(screen.getByRole('button', { name: 'Save' }));

    await waitFor(() => expect(put).toEqual({ name: 'Web tier', selector: 'role=web', priority: 30 }));
  });

  it('deletes a group once the operator has confirmed it', async () => {
    const user = userEvent.setup();
    let deleted = 0;
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [group()] },
      'DELETE /api/v1/orgs/acme/monitoring-groups/g1': () => {
        deleted += 1;
        return {};
      },
    });
    renderPage();

    await user.click(await screen.findByRole('button', { name: 'Actions for Web tier' }));
    await user.click(screen.getByRole('menuitem', { name: 'Delete…' }));
    // The operator is told what else goes with it.
    expect(await acceptConfirm(user)).toContain('check definitions bound to it are deleted');
    await waitFor(() => expect(deleted).toBe(1));
  });

  // Review finding 5: the guard used to replace the whole page, taking
  // the only link back to the definitions with it.
  it('keeps the section tabs when the groups list fails', async () => {
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/monitoring-groups': () =>
        new Response('{"detail":"boom"}', { status: 500, headers: { 'Content-Type': 'application/json' } }),
    });
    renderPage();

    expect(await screen.findByText('Something went wrong')).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'Checks' })).toBeInTheDocument();
  });

  it('creates a group with the name, selector and priority that were typed', async () => {
    const user = userEvent.setup();
    let posted: unknown;
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'POST /api/v1/orgs/acme/monitoring-groups/preview': { count: 1, hosts: [{ id: 'h1', name: 'web-1', monitored: true }] },
      'POST /api/v1/orgs/acme/monitoring-groups': (req: MockRequest) => {
        posted = req.body;
        return { group: group() };
      },
    });
    renderPage();

    await user.click(await screen.findByRole('button', { name: 'New group' }));
    await user.type(screen.getByLabelText('Name'), 'Web tier');
    await user.type(screen.getByLabelText('Selector'), 'role=web');
    await user.clear(screen.getByLabelText('Priority'));
    await user.type(screen.getByLabelText('Priority'), '10');
    await user.click(screen.getByRole('button', { name: 'Save' }));

    await waitFor(() => expect(posted).toEqual({ name: 'Web tier', selector: 'role=web', priority: 10 }));
  });

  it('lists a group\'s hosts with why each is there, and adds, excludes and removes entries', async () => {
    const user = userEvent.setup();
    const puts: unknown[] = [];
    const deletes: string[] = [];
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [group()] },
      'GET /api/v1/orgs/acme/monitoring-groups/g1/members': members(),
      'GET /api/v1/orgs/acme/hosts': { hosts: [{ id: 'h9', name: 'cache-1' }], next_cursor: '' },
      'PUT /api/v1/orgs/acme/monitoring-groups/g1/members/h9': (req: MockRequest) => {
        puts.push(req.body);
        return { member: { group_id: 'g1', host_id: 'h9', mode: 'added', updated_at: '' } };
      },
      'PUT /api/v1/orgs/acme/monitoring-groups/g1/members/h1': (req: MockRequest) => {
        puts.push(req.body);
        return { member: { group_id: 'g1', host_id: 'h1', mode: 'excluded', updated_at: '' } };
      },
      'DELETE /api/v1/orgs/acme/monitoring-groups/g1/members/h3': () => {
        deletes.push('h3');
        return {};
      },
      'DELETE /api/v1/orgs/acme/monitoring-groups/g1/members/h2': () => {
        deletes.push('h2');
        return {};
      },
    });
    renderPage();

    await user.click(await screen.findByRole('button', { name: 'Actions for Web tier' }));
    await user.click(screen.getByRole('menuitem', { name: 'Hosts' }));
    const dialog = await screen.findByRole('dialog', { name: 'Hosts of Web tier' });
    expect(await within(dialog).findByText('2 members')).toBeInTheDocument();
    const list = within(dialog).getByRole('list', { name: 'Hosts of the group' });
    const rows = within(list).getAllByRole('listitem');
    expect(rows.map((r) => r.getAttribute('data-source'))).toEqual(['added', 'selector', 'excluded']);
    expect(within(rows[0]).getByText('added')).toBeInTheDocument();
    expect(within(rows[0]).getByText('not monitored')).toBeInTheDocument();
    expect(within(rows[1]).getByText('via selector')).toBeInTheDocument();
    expect(within(rows[2]).getByText('excluded')).toBeInTheDocument();

    await user.click(within(dialog).getByRole('button', { name: 'Exclude web-1' }));
    await user.click(within(dialog).getByRole('button', { name: 'Remove db-1' }));
    await user.click(within(dialog).getByRole('button', { name: 'Include again web-2' }));
    await waitFor(() => expect(deletes).toEqual(['h3', 'h2']));

    await user.click(within(dialog).getByRole('combobox', { name: 'Choose a host' }));
    await user.click(await screen.findByRole('option', { name: 'cache-1' }));
    await user.click(within(dialog).getByRole('button', { name: 'Add' }));
    await waitFor(() => expect(puts).toEqual([{ mode: 'excluded' }, { mode: 'added' }]));
  });

  it('previews a saved group with its added and excluded hosts, an empty selector included', async () => {
    const user = userEvent.setup();
    const asked: unknown[] = [];
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [group()] },
      'POST /api/v1/orgs/acme/monitoring-groups/preview': (req: MockRequest) => {
        asked.push(req.body);
        return members();
      },
    });
    renderPage();

    await user.click(await screen.findByRole('button', { name: 'Actions for Web tier' }));
    await user.click(screen.getByRole('menuitem', { name: 'Edit' }));
    // The count is the group's members, not the selector's matches.
    expect(await screen.findByText('2 members (1 by selector, 1 added, 1 excluded)')).toBeInTheDocument();
    expect(screen.getByText('db-1 (not monitored) · added')).toBeInTheDocument();
    expect(screen.getByText('web-2 · excluded')).toBeInTheDocument();
    expect(asked[0]).toEqual({ selector: 'role=web', group_id: 'g1' });

    // A saved group may drop its selector: its added hosts still count.
    await user.clear(screen.getByLabelText('Selector'));
    await waitFor(() => expect(asked).toContainEqual({ selector: '', group_id: 'g1' }));
  });

  it('says a saved group would have no members, rather than that its selector matches nothing', async () => {
    const user = userEvent.setup();
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [group()] },
      'POST /api/v1/orgs/acme/monitoring-groups/preview': { count: 0, hosts: [{ id: 'h1', name: 'web-1', monitored: true, source: 'excluded' }] },
    });
    renderPage();
    await user.click(await screen.findByRole('button', { name: 'Actions for Web tier' }));
    await user.click(screen.getByRole('menuitem', { name: 'Edit' }));
    const none = await screen.findByText('No members (0 by selector, 0 added, 1 excluded)');
    expect(none).toHaveAttribute('data-no-match', 'true');
  });

  it('says the hosts dialog is loading, and reports a failed load and a failed write', async () => {
    const user = userEvent.setup();
    let release: () => void = () => {};
    const loaded = new Promise<void>((resolve) => {
      release = resolve;
    });
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [group(), group({ id: 'g2', name: 'Broken' })] },
      'GET /api/v1/orgs/acme/monitoring-groups/g1/members': async () => {
        await loaded;
        return members();
      },
      'GET /api/v1/orgs/acme/monitoring-groups/g2/members': () =>
        new Response('{"detail":"boom"}', { status: 500, headers: { 'Content-Type': 'application/problem+json' } }),
      'PUT /api/v1/orgs/acme/monitoring-groups/g1/members/h1': () =>
        new Response('{"detail":"not found"}', { status: 404, headers: { 'Content-Type': 'application/problem+json' } }),
    });
    renderPage();

    await user.click(await screen.findByRole('button', { name: 'Actions for Web tier' }));
    await user.click(screen.getByRole('menuitem', { name: 'Hosts' }));
    const dialog = await screen.findByRole('dialog', { name: 'Hosts of Web tier' });
    expect(within(dialog).getByText('Loading the hosts…')).toBeInTheDocument();
    release();
    await user.click(await within(dialog).findByRole('button', { name: 'Exclude web-1' }));
    expect(await within(dialog).findByRole('alert')).toHaveTextContent('not found');
    await user.click(within(dialog).getByRole('button', { name: 'Close' }));

    await user.click(screen.getByRole('button', { name: 'Actions for Broken' }));
    await user.click(screen.getByRole('menuitem', { name: 'Hosts' }));
    const broken = await screen.findByRole('dialog', { name: 'Hosts of Broken' });
    expect(await within(broken).findByRole('alert')).toHaveTextContent('Could not load the hosts of this group');
  });

  // Backlog 4.1a: nested groups.
  const tree = () => [
    group({ id: 'p', name: 'Customer A', selector: '', depth: 1, path: [], member_count: 3, direct_count: 0 }),
    group({ id: 'c', name: 'Web', parent_id: 'p', membership_mode: 'independent', depth: 2, path: ['Customer A'], member_count: 2, direct_count: 2 }),
    group({ id: 'z', name: 'Zed', depth: 1, path: [] }),
  ];

  it('lists groups as a tree that folds, with the members of the child groups counted', async () => {
    const user = userEvent.setup();
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: tree().reverse() },
    });
    renderPage();

    const web = await screen.findByText('Web');
    const names = screen.getAllByText(/^(Customer A|Web|Zed)$/).map((el) => el.textContent);
    expect(names).toEqual(['Customer A', 'Web', 'Zed']);
    expect(web.closest('[data-depth]')).toHaveAttribute('data-depth', '2');
    expect(screen.getByText('Folder of groups')).toBeInTheDocument();
    expect(screen.getByText('(0 direct)')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Hide the groups under Customer A' }));
    expect(screen.queryByText('Web')).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Show the groups under Customer A' }));
    expect(await screen.findByText('Web')).toBeInTheDocument();
  });

  it('creates a child under a folder as Independent, and warns that within the folder it would be empty', async () => {
    const user = userEvent.setup();
    let posted: unknown;
    const previews: unknown[] = [];
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: tree() },
      'POST /api/v1/orgs/acme/monitoring-groups/preview': (req: MockRequest) => {
        previews.push(req.body);
        return { count: 0, hosts: [] };
      },
      'POST /api/v1/orgs/acme/monitoring-groups': (req: MockRequest) => {
        posted = req.body;
        return { group: group() };
      },
    });
    renderPage();

    await user.click(await screen.findByRole('button', { name: 'New group' }));
    await user.type(screen.getByLabelText('Name'), 'Db');
    await user.click(screen.getByRole('combobox', { name: 'Parent group' }));
    await user.click(await screen.findByRole('option', { name: 'Customer A' }));
    expect(screen.getByRole('radio', { name: 'Independent' })).toBeChecked();
    expect(screen.queryByText(/would stay empty/)).not.toBeInTheDocument();
    await user.click(screen.getByRole('radio', { name: 'Only hosts of the parent group' }));
    expect(screen.getByText(/would stay empty/)).toBeInTheDocument();
    await user.click(screen.getByRole('radio', { name: 'Independent' }));
    await user.type(screen.getByLabelText('Selector'), 'role=db');
    await waitFor(() => expect(previews).toContainEqual({ selector: 'role=db', parent_id: 'p', membership_mode: 'independent' }));
    await user.click(screen.getByRole('button', { name: 'Save' }));

    await waitFor(() =>
      expect(posted).toEqual({ name: 'Db', selector: 'role=db', priority: 0, parent_id: 'p', membership_mode: 'independent' }),
    );
  });

  it('offers no parent that would put a group under itself or its own child', async () => {
    const user = userEvent.setup();
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: tree() },
      'POST /api/v1/orgs/acme/monitoring-groups/preview': { count: 0, hosts: [] },
    });
    renderPage();

    await user.click(await screen.findByRole('button', { name: 'Actions for Customer A' }));
    await user.click(screen.getByRole('menuitem', { name: 'Edit' }));
    await user.click(screen.getByRole('combobox', { name: 'Parent group' }));
    const options = (await screen.findAllByRole('option')).map((o) => o.textContent);
    expect(options.join('|')).toContain('Zed');
    expect(options.join('|')).not.toContain('Customer A / Web');
  });

  it('names the child group a member comes through', async () => {
    const user = userEvent.setup();
    mockApi({
      'GET /api/v1/orgs/acme': org('viewer'),
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: tree() },
      'GET /api/v1/orgs/acme/monitoring-groups/p/members': {
        count: 1,
        hosts: [{ id: 'h1', name: 'web-1', monitored: true, source: 'child', via: { id: 'c', name: 'Web' } }],
      },
    });
    renderPage();

    await user.click(await screen.findByRole('button', { name: 'Actions for Customer A' }));
    await user.click(screen.getByRole('menuitem', { name: 'Hosts' }));
    const dialog = await screen.findByRole('dialog', { name: 'Hosts of Customer A' });
    expect(await within(dialog).findByText('via Web')).toBeInTheDocument();
  });

  // Fix round 1, M-4: a flat group's save carries no place, so an older
  // server still takes it; a nested group's save says its place, and
  // moving one to the top level says so with null.
  it('says a group’s place only when it has one or it changed', async () => {
    const user = userEvent.setup();
    const puts: unknown[] = [];
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: tree() },
      'POST /api/v1/orgs/acme/monitoring-groups/preview': { count: 0, hosts: [] },
      'PUT /api/v1/orgs/acme/monitoring-groups/c': (req: MockRequest) => {
        puts.push(req.body);
        return { group: group() };
      },
    });
    renderPage();

    await user.click(await screen.findByRole('button', { name: 'Actions for Web' }));
    await user.click(screen.getByRole('menuitem', { name: 'Edit' }));
    await user.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(puts).toHaveLength(1));
    expect(puts[0]).toMatchObject({ parent_id: 'p', membership_mode: 'independent' });

    await user.click(await screen.findByRole('button', { name: 'Actions for Web' }));
    await user.click(screen.getByRole('menuitem', { name: 'Edit' }));
    await user.click(screen.getByRole('combobox', { name: 'Parent group' }));
    await user.click(await screen.findByRole('option', { name: 'None (top level)' }));
    await user.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(puts).toHaveLength(2));
    expect(puts[1]).toMatchObject({ parent_id: null, membership_mode: null });
  });
});
