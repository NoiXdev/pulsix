import { afterEach, describe, expect, it } from 'vitest';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createRootRoute, createRoute, createRouter, createMemoryHistory, RouterProvider } from '@tanstack/react-router';
import { I18nProvider } from '../i18n/I18nProvider.tsx';
import { ToastProvider } from '../ui/toast.tsx';
import { mockApi } from '../test/mockApi.ts';
import { lastOrg } from '../lib/lastOrg.ts';
import { OrgLayout } from './OrgLayout.tsx';
import { ALERT_DOT, REQUEST_DOT } from '../features/browsertab/faviconMarks.ts';

afterEach(() => {
  sessionStorage.clear();
});

const ME_OK = {
  user: { id: 'u1', email: 'tim@acme.io', display_name: 'Tim R.' },
  mfa_complete: true,
  totp_confirmed: true,
  instance_admin: false,
};
const ORGS_OK = { orgs: [{ id: 'o1', slug: 'acme', name: 'Acme Hosting', role: 'owner', created_at: '2026-01-01T00:00:00Z' }] };
const ORG_OK = { org: { id: 'o1', slug: 'acme', name: 'Acme Hosting', role: 'owner', created_at: '2026-01-01T00:00:00Z' } };

function renderAt(initialPath: string, locale?: 'de') {
  const rootRoute = createRootRoute();
  const loginRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/login',
    validateSearch: (s: Record<string, unknown>) => ({ step: typeof s.step === 'string' ? s.step : undefined }),
    component: () => <div>LOGIN PAGE</div>,
  });
  const enrolRoute = createRoute({ getParentRoute: () => rootRoute, path: '/account/enrol', component: () => <div>ENROLMENT</div> });
  const passwordRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/account/password',
    component: () => <div>CHANGE PASSWORD</div>,
  });
  const orgRoute = createRoute({ getParentRoute: () => rootRoute, path: '/o/$org', component: OrgLayout });
  const membersRoute = createRoute({
    getParentRoute: () => orgRoute,
    path: '/settings/members',
    component: () => <div>MEMBERS PAGE</div>,
  });
  const generalRoute = createRoute({
    getParentRoute: () => orgRoute,
    path: '/settings/general',
    component: () => <div>GENERAL PAGE</div>,
  });
  const hostsRoute = createRoute({ getParentRoute: () => orgRoute, path: '/hosts', component: () => <div>HOSTS PAGE</div> });
  const hostRoute = createRoute({ getParentRoute: () => orgRoute, path: '/hosts/$id', component: () => <div>HOST PAGE</div> });
  const groupRoute = createRoute({ getParentRoute: () => orgRoute, path: '/groups/$id', component: () => <div>GROUP PAGE</div> });
  const newPlaybookRoute = createRoute({ getParentRoute: () => orgRoute, path: '/playbooks/new', component: () => <div>NEW PLAYBOOK PAGE</div> });
  const playbookRoute = createRoute({ getParentRoute: () => orgRoute, path: '/playbooks/$id', component: () => <div>PLAYBOOK PAGE</div> });
  const routeTree = rootRoute.addChildren([
    loginRoute,
    enrolRoute,
    passwordRoute,
    orgRoute.addChildren([hostsRoute, hostRoute, groupRoute, newPlaybookRoute, playbookRoute, membersRoute, generalRoute]),
  ]);
  const router = createRouter({ routeTree, history: createMemoryHistory({ initialEntries: [initialPath] }) });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });

  const view = render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale={locale ?? 'en'}>
        <ToastProvider>
          <RouterProvider router={router} />
        </ToastProvider>
      </I18nProvider>
    </QueryClientProvider>,
  );
  return { router, unmount: view.unmount };
}

describe('OrgLayout (Important 7 error handling + breadcrumbs)', () => {
  it('shows the demo-mode strip in the notice slot while the second factor is optional', async () => {
    mockApi({
      'GET /api/v1/orgs/acme': ORG_OK,
      'GET /api/v1/auth/me': { ...ME_OK, totp_confirmed: false, mfa_enrolment_required: false },
      'GET /api/v1/orgs': ORGS_OK,
      'GET /api/v1/setup/status': { completed: true, version: 'dev', default_locale: 'en', mfa_optional: true },
    });
    renderAt('/o/acme/hosts');

    expect(await screen.findByText('HOSTS PAGE')).toBeInTheDocument();
    expect(await screen.findByText('Demo mode: the second factor is optional on this instance.')).toBeInTheDocument();
  });

  it('remembers the organization, so the settings area can lead back to it', async () => {
    mockApi({
      'GET /api/v1/orgs/acme': ORG_OK,
      'GET /api/v1/auth/me': ME_OK,
      'GET /api/v1/orgs': ORGS_OK,
    });
    renderAt('/o/acme/hosts');

    expect(await screen.findByText('HOSTS PAGE')).toBeInTheDocument();
    expect(lastOrg()).toBe('acme');
  });

  it('renders the page with breadcrumbs derived from the real route (Settings > Members)', async () => {
    mockApi({
      'GET /api/v1/orgs/acme': ORG_OK,
      'GET /api/v1/auth/me': ME_OK,
      'GET /api/v1/orgs': ORGS_OK,
    });
    renderAt('/o/acme/settings/members');

    expect(await screen.findByText('MEMBERS PAGE')).toBeInTheDocument();
    const header = document.querySelector('header');
    expect(header).toHaveTextContent('SettingsMembers');
  });

  it('names the host in the breadcrumbs instead of its id', async () => {
    const id = '550e8400-e29b-41d4-a716-446655440000';
    mockApi({
      'GET /api/v1/orgs/acme': ORG_OK,
      'GET /api/v1/auth/me': ME_OK,
      'GET /api/v1/orgs': ORGS_OK,
      [`GET /api/v1/orgs/acme/hosts/${id}`]: { host: { id, name: 'web-04.fra', zone_id: 'z1', address: '', managed: false, monitored: false, revision: 1 } },
    });
    renderAt(`/o/acme/hosts/${id}`);

    expect(await screen.findByText('HOST PAGE')).toBeInTheDocument();
    const header = document.querySelector('header');
    await waitFor(() => expect(header).toHaveTextContent('Hostsweb-04.fra'));
  });

  it('names a group and its ancestors in the breadcrumbs', async () => {
    const summary = (id: string, name: string, parent_id?: string) => ({
      id, name, parent_id, description: '', members: 0, group_fields: 0, host_fields: 0, complete: true, revision: 1,
    });
    mockApi({
      'GET /api/v1/orgs/acme': ORG_OK,
      'GET /api/v1/auth/me': ME_OK,
      'GET /api/v1/orgs': ORGS_OK,
      'GET /api/v1/orgs/acme/inventory/groups': {
        groups: [summary('p1', 'prod'), summary('g1', 'web', 'p1'), summary('c1', 'web_eu', 'g1'), summary('x1', 'other')],
      },
    });
    renderAt('/o/acme/groups/c1');

    expect(await screen.findByText('GROUP PAGE')).toBeInTheDocument();
    const header = document.querySelector('header');
    await waitFor(() => expect(header).toHaveTextContent('Groupsprodwebweb_eu'));
    expect(within(header as HTMLElement).getByText('web_eu')).toHaveClass('font-semibold');
  });

  it('names a playbook in the breadcrumbs', async () => {
    mockApi({
      'GET /api/v1/orgs/acme': ORG_OK,
      'GET /api/v1/auth/me': ME_OK,
      'GET /api/v1/orgs': ORGS_OK,
      'GET /api/v1/orgs/acme/playbooks': {
        playbooks: [
          { id: 'p1', source: 'editor', summary: 'Install nginx', created_at: '', updated_at: '' },
          { id: 'p2', source: 'repo', summary: '', path: 'site.yml', repo_id: 'r1', created_at: '', updated_at: '' },
        ],
      },
    });
    renderAt('/o/acme/playbooks/p2');
    expect(await screen.findByText('PLAYBOOK PAGE')).toBeInTheDocument();
    const header = document.querySelector('header');
    await waitFor(() => expect(header).toHaveTextContent('Playbookssite.yml'));
  });

  it('names the new playbook page in the breadcrumbs', async () => {
    mockApi({ 'GET /api/v1/orgs/acme': ORG_OK, 'GET /api/v1/auth/me': ME_OK, 'GET /api/v1/orgs': ORGS_OK });
    renderAt('/o/acme/playbooks/new');
    expect(await screen.findByText('NEW PLAYBOOK PAGE')).toBeInTheDocument();
    await waitFor(() => expect(document.querySelector('header')).toHaveTextContent('PlaybooksNew playbook'));
  });

  it('swaps the organization navigation for the settings navigation under /settings', async () => {
    mockApi({
      'GET /api/v1/orgs/acme': ORG_OK,
      'GET /api/v1/auth/me': { ...ME_OK, instance_admin: true },
      'GET /api/v1/orgs': ORGS_OK,
    });
    renderAt('/o/acme/settings/general');

    expect(await screen.findByText('GENERAL PAGE')).toBeInTheDocument();
    const nav = screen.getByRole('navigation', { name: 'Settings' });
    expect(within(nav).getByRole('link', { name: 'Back to Acme Hosting' })).toBeInTheDocument();
    expect(within(nav).queryByRole('group', { name: 'My account' })).not.toBeInTheDocument();
    expect(within(nav).queryByRole('link', { name: 'Security' })).not.toBeInTheDocument();
    expect(within(nav).getByRole('group', { name: 'Organization · Acme Hosting' })).toBeInTheDocument();
    expect(within(nav).getByRole('group', { name: 'Alerting' })).toBeInTheDocument();
    expect(within(nav).getByRole('group', { name: 'Instance' })).toBeInTheDocument();
    expect(screen.queryByRole('combobox', { name: 'Organization' })).not.toBeInTheDocument();
    expect(screen.queryByRole('link', { name: /^Hosts/ })).not.toBeInTheDocument();
    expect(document.querySelector('header')).toHaveTextContent('SettingsGeneral');
  });

  it('shows a viewer only Organization, and keeps the organization navigation elsewhere', async () => {
    mockApi({
      'GET /api/v1/orgs/acme': { org: { ...ORG_OK.org, role: 'viewer' } },
      'GET /api/v1/auth/me': ME_OK,
      'GET /api/v1/orgs': ORGS_OK,
    });
    renderAt('/o/acme/settings/general');

    const nav = await screen.findByRole('navigation', { name: 'Settings' });
    expect(within(nav).getByRole('group', { name: 'Organization · Acme Hosting' })).toBeInTheDocument();
    expect(within(nav).queryByRole('group', { name: 'Alerting' })).not.toBeInTheDocument();
    expect(within(nav).queryByRole('group', { name: 'Instance' })).not.toBeInTheDocument();
  });

  it('keeps the organization navigation on an ordinary page', async () => {
    mockApi({ 'GET /api/v1/orgs/acme': ORG_OK, 'GET /api/v1/auth/me': ME_OK, 'GET /api/v1/orgs': ORGS_OK });
    renderAt('/o/acme/hosts');
    expect(await screen.findByText('HOSTS PAGE')).toBeInTheDocument();
    expect(screen.getByRole('combobox', { name: 'Organization' })).toBeInTheDocument();
    expect(screen.queryByRole('group', { name: 'My account' })).not.toBeInTheDocument();
  });

  it('shows the number of pending run requests beside Runs, from the count route', async () => {
    let listed = false;
    mockApi({
      'GET /api/v1/orgs/acme': ORG_OK,
      'GET /api/v1/auth/me': ME_OK,
      'GET /api/v1/orgs': ORGS_OK,
      // The count, not the length of a list the server caps.
      'GET /api/v1/orgs/acme/run-requests/pending-count': { count: 7 },
      'GET /api/v1/orgs/acme/run-requests': () => {
        listed = true;
        return { requests: [{ id: 'a' }, { id: 'b' }] };
      },
    });
    renderAt('/o/acme/hosts');

    expect(await screen.findByText('7 pending run requests')).toBeInTheDocument();
    expect(listed).toBe(false);
  });

  it('falls back to the length of the pending list when the manager has no count route', async () => {
    let counted = 0;
    mockApi({
      'GET /api/v1/orgs/acme': ORG_OK,
      'GET /api/v1/auth/me': ME_OK,
      'GET /api/v1/orgs': ORGS_OK,
      'GET /api/v1/orgs/acme/run-requests/pending-count': () => {
        counted += 1;
        return new Response(JSON.stringify({ detail: 'not found' }), {
          status: 404,
          headers: { 'Content-Type': 'application/json' },
        });
      },
      'GET /api/v1/orgs/acme/run-requests': (req: { search: URLSearchParams }) => {
        expect(req.search.get('status')).toBe('pending');
        return { requests: [{ id: 'a' }, { id: 'b' }, { id: 'c' }] };
      },
    });
    renderAt('/o/acme/hosts');

    expect(await screen.findByText('3 pending run requests')).toBeInTheDocument();
    expect(counted).toBe(1);
  });

  it('shows no badge when the count route fails with anything but 404', async () => {
    let listed = false;
    mockApi({
      'GET /api/v1/orgs/acme': ORG_OK,
      'GET /api/v1/auth/me': ME_OK,
      'GET /api/v1/orgs': ORGS_OK,
      'GET /api/v1/orgs/acme/run-requests/pending-count': () =>
        new Response(JSON.stringify({ detail: 'boom' }), { status: 500, headers: { 'Content-Type': 'application/json' } }),
      'GET /api/v1/orgs/acme/run-requests': () => {
        listed = true;
        return { requests: [{ id: 'a' }] };
      },
    });
    renderAt('/o/acme/hosts');

    await screen.findByText('HOSTS PAGE');
    await waitFor(() => expect(screen.queryByText(/pending run request/)).not.toBeInTheDocument());
    expect(listed).toBe(false);
  });

  it('shows the manager version from the setup status in the shell', async () => {
    mockApi({
      'GET /api/v1/orgs/acme': ORG_OK,
      'GET /api/v1/auth/me': ME_OK,
      'GET /api/v1/orgs': ORGS_OK,
      'GET /api/v1/setup/status': { completed: true, version: '0.2.0' },
    });
    renderAt('/o/acme/hosts');

    expect(await screen.findByTitle('Pulsix version')).toHaveTextContent('v0.2.0');
  });

  it('redirects to /login on a 401 instead of hanging on "Loading…"', async () => {
    mockApi({
      'GET /api/v1/orgs/acme': () => new Response(JSON.stringify({ detail: 'login required' }), { status: 401 }),
      'GET /api/v1/auth/me': ME_OK,
      'GET /api/v1/orgs': ORGS_OK,
    });
    renderAt('/o/acme/hosts');

    expect(await screen.findByText('LOGIN PAGE')).toBeInTheDocument();
  });

  it.each([
    [true, 'ENROLMENT'],
    [false, 'LOGIN PAGE'],
  ])(
    'sends a session that is not MFA-complete (enrolment required: %s) on to %s without requesting the organization',
    async (enrolmentRequired, landing) => {
      let orgRequested = false;
      mockApi({
        'GET /api/v1/auth/me': { ...ME_OK, mfa_complete: false, mfa_enrolment_required: enrolmentRequired },
        'GET /api/v1/orgs/acme': () => {
          orgRequested = true;
          return ORG_OK;
        },
        'GET /api/v1/orgs': ORGS_OK,
      });
      renderAt('/o/acme/hosts');

      expect(await screen.findByText(landing)).toBeInTheDocument();
      expect(orgRequested).toBe(false);
    },
  );

  it('sends a session whose account must change its password to /account/password without requesting the organization', async () => {
    let orgRequested = false;
    mockApi({
      'GET /api/v1/auth/me': { ...ME_OK, mfa_enrolment_required: false, must_change_password: true },
      'GET /api/v1/orgs/acme': () => {
        orgRequested = true;
        return ORG_OK;
      },
      'GET /api/v1/orgs': ORGS_OK,
    });
    renderAt('/o/acme/hosts');

    expect(await screen.findByText('CHANGE PASSWORD')).toBeInTheDocument();
    expect(orgRequested).toBe(false);
  });

  it('shows a friendly "no access" page on a 403 rather than hanging', async () => {
    mockApi({
      'GET /api/v1/orgs/acme': () => new Response(JSON.stringify({ detail: 'forbidden' }), { status: 403 }),
      'GET /api/v1/auth/me': ME_OK,
      'GET /api/v1/orgs': ORGS_OK,
    });
    renderAt('/o/acme/hosts');

    expect(await screen.findByText('You do not have access')).toBeInTheDocument();
    expect(screen.queryByText('Loading…')).not.toBeInTheDocument();
  });

  it.each([
    [true, ['Acme Hosting', 'New organization']],
    [false, ['Acme Hosting']],
  ])('offers the org switcher a create entry only to an instance admin (admin: %s)', async (admin, labels) => {
    const user = userEvent.setup();
    mockApi({
      'GET /api/v1/orgs/acme': ORG_OK,
      'GET /api/v1/auth/me': { ...ME_OK, instance_admin: admin },
      'GET /api/v1/orgs': ORGS_OK,
    });
    renderAt('/o/acme/hosts');

    await user.click(await screen.findByRole('combobox', { name: 'Organization' }));
    expect(screen.getAllByRole('option').map((o) => o.getAttribute('data-label'))).toEqual(labels);
  });

  it('opens the create dialog from the switcher entry', async () => {
    const user = userEvent.setup();
    mockApi({
      'GET /api/v1/orgs/acme': ORG_OK,
      'GET /api/v1/auth/me': { ...ME_OK, instance_admin: true },
      'GET /api/v1/orgs': ORGS_OK,
    });
    renderAt('/o/acme/hosts');

    await user.click(await screen.findByRole('combobox', { name: 'Organization' }));
    await user.click(screen.getByRole('option', { name: 'New organization' }));

    expect(await screen.findByRole('dialog', { name: 'New organization' })).toBeInTheDocument();
  });

  it('switches to another organization from the switcher, and stays put on the current one', async () => {
    const user = userEvent.setup();
    mockApi({
      'GET /api/v1/orgs/acme': ORG_OK,
      'GET /api/v1/orgs/beta': { org: { ...ORG_OK.org, id: 'o2', slug: 'beta', name: 'Beta Ltd' } },
      'GET /api/v1/auth/me': ME_OK,
      'GET /api/v1/orgs': { orgs: [...ORGS_OK.orgs, { id: 'o2', slug: 'beta', name: 'Beta Ltd', role: 'owner', created_at: '2026-01-01T00:00:00Z' }] },
    });
    const { router } = renderAt('/o/acme/playbooks/new');
    await screen.findByText('NEW PLAYBOOK PAGE');
    await user.click(screen.getByRole('combobox', { name: 'Organization' }));
    await user.click(screen.getByRole('option', { name: 'Acme Hosting' }));
    expect(router.state.location.pathname).toBe('/o/acme/playbooks/new');
    await user.click(screen.getByRole('combobox', { name: 'Organization' }));
    await user.click(screen.getByRole('option', { name: 'Beta Ltd' }));
    await waitFor(() => expect(router.state.location.pathname).toBe('/o/beta/hosts'));
  });

  it('closes the new-organization dialog on Cancel', async () => {
    const user = userEvent.setup();
    mockApi({
      'GET /api/v1/orgs/acme': ORG_OK,
      'GET /api/v1/auth/me': { ...ME_OK, instance_admin: true },
      'GET /api/v1/orgs': ORGS_OK,
    });
    renderAt('/o/acme/hosts');
    await user.click(await screen.findByRole('combobox', { name: 'Organization' }));
    await user.click(screen.getByRole('option', { name: 'New organization' }));
    const dialog = await screen.findByRole('dialog', { name: 'New organization' });
    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'New organization' })).not.toBeInTheDocument());
  });

  describe('the lock button', () => {
    const failure = (status: number, detail: string) => new Response(JSON.stringify({ detail }), { status, headers: { 'Content-Type': 'application/json' } });
    function lockApi(pinSet: boolean, lock: () => unknown, extra: Record<string, unknown> = {}) {
      mockApi({
        'GET /api/v1/orgs/acme': ORG_OK,
        'GET /api/v1/auth/me': { ...ME_OK, lock_pin_set: pinSet },
        'GET /api/v1/orgs': ORGS_OK,
        'POST /api/v1/auth/lock': lock,
        ...extra,
      });
    }

    it('locks at once when a PIN is set', async () => {
      const user = userEvent.setup();
      let locks = 0;
      lockApi(true, () => (locks++, { ok: true }));
      renderAt('/o/acme/hosts');
      await screen.findByText('HOSTS PAGE');
      await user.click(screen.getByRole('button', { name: 'Lock session' }));
      await waitFor(() => expect(locks).toBe(1));
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    });

    it('asks for a PIN first when none is set, then sets it and locks', async () => {
      const user = userEvent.setup();
      const calls: string[] = [];
      lockApi(false, () => (calls.push('lock'), { ok: true }), { 'PUT /api/v1/auth/lock/pin': () => (calls.push('pin'), { ok: true }) });
      renderAt('/o/acme/hosts');
      await screen.findByText('HOSTS PAGE');
      await user.click(screen.getByRole('button', { name: 'Lock session' }));
      const dialog = await screen.findByRole('dialog');
      expect(calls).toEqual([]);
      await user.type(within(dialog).getByLabelText('PIN'), '1234');
      await user.type(within(dialog).getByLabelText('Repeat the PIN'), '1234');
      await waitFor(() => expect(calls).toEqual(['pin', 'lock']));
      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    });

    it('asks for a PIN when another tab removed it meanwhile', async () => {
      const user = userEvent.setup();
      lockApi(true, () => failure(409, 'lock_pin_missing'));
      renderAt('/o/acme/hosts');
      await screen.findByText('HOSTS PAGE');
      await user.click(screen.getByRole('button', { name: 'Lock session' }));
      expect(await screen.findByLabelText('Repeat the PIN')).toBeInTheDocument();
    });

    it('says so when the session could not be locked', async () => {
      const user = userEvent.setup();
      lockApi(true, () => failure(500, 'internal error'));
      renderAt('/o/acme/hosts');
      await screen.findByText('HOSTS PAGE');
      await user.click(screen.getByRole('button', { name: 'Lock session' }));
      expect(await screen.findByText('The session could not be locked. Try again.')).toBeInTheDocument();
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    });
  });

  it.each([
    [undefined, 'Owner'],
    ['de' as const, 'Inhaber'],
  ])('labels the user\'s role in the active language (%s)', async (locale, label) => {
    mockApi({
      'GET /api/v1/orgs/acme': ORG_OK,
      'GET /api/v1/auth/me': ME_OK,
      'GET /api/v1/orgs': ORGS_OK,
    });
    renderAt('/o/acme/hosts', locale);

    expect(await screen.findByText('HOSTS PAGE')).toBeInTheDocument();
    expect(screen.getByText('Tim R.').parentElement).toHaveTextContent(label);
  });

  describe('browser tab (backlog 2.148)', () => {
    const FAVICON = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"/>';
    const orgAs = (role: string, slug = 'acme') => ({ org: { ...ORG_OK.org, slug, role } });
    const svgIcon = () => document.head.querySelector('link[rel~="icon"][type="image/svg+xml"]');
    const iconSvg = () => {
      const href = svgIcon()?.getAttribute('href') ?? '';
      return href.startsWith('data:') ? decodeURIComponent(href.slice('data:image/svg+xml,'.length)) : '';
    };

    function addIcon() {
      const link = document.createElement('link');
      link.setAttribute('rel', 'icon');
      link.setAttribute('type', 'image/svg+xml');
      link.setAttribute('href', '/favicon.svg');
      document.head.appendChild(link);
    }

    function routes(role: string, pending: number, alerts: number) {
      return {
        'GET /api/v1/orgs/acme': orgAs(role),
        'GET /api/v1/auth/me': ME_OK,
        'GET /api/v1/orgs': ORGS_OK,
        'GET /api/v1/orgs/acme/run-requests/pending-count': { count: pending },
        'GET /api/v1/orgs/acme/alerts': { alerts: [], next_cursor: '', total: alerts },
        'GET /favicon.svg': () => new Response(FAVICON, { status: 200, headers: { 'Content-Type': 'image/svg+xml' } }),
      };
    }

    it('prefixes the tab title with the pending count for an approver and restores it on unmount', async () => {
      document.title = 'Pulsix';
      addIcon();
      mockApi(routes('operator', 3, 0));
      const { unmount } = renderAt('/o/acme/hosts');

      await waitFor(() => expect(document.title).toBe('(3) Pulsix'));
      await waitFor(() => expect(iconSvg()).toContain(REQUEST_DOT));
      expect(iconSvg()).not.toContain(ALERT_DOT);

      unmount();
      expect(document.title).toBe('Pulsix');
      expect(svgIcon()?.getAttribute('href')).toBe('/favicon.svg');
    });

    it('shows no tab count to a role that cannot approve, while the navigation still shows the badge', async () => {
      document.title = 'Pulsix';
      addIcon();
      mockApi(routes('viewer', 7, 0));
      renderAt('/o/acme/hosts');

      expect(await screen.findByText('7 pending run requests')).toBeInTheDocument();
      await new Promise((r) => setTimeout(r, 20));
      expect(document.title).toBe('Pulsix');
      expect(svgIcon()?.getAttribute('href')).toBe('/favicon.svg');
    });

    it('marks open alerts on the icon for every member who reads alerts, not in the title', async () => {
      document.title = 'Pulsix';
      addIcon();
      mockApi(routes('viewer', 0, 2));
      renderAt('/o/acme/hosts');

      await waitFor(() => expect(iconSvg()).toContain(ALERT_DOT));
      expect(iconSvg()).not.toContain(REQUEST_DOT);
      expect(document.title).toBe('Pulsix');
    });

    it('clears the marks when switching to an organization with nothing pending', async () => {
      document.title = 'Pulsix';
      addIcon();
      mockApi({
        ...routes('owner', 2, 1),
        'GET /api/v1/orgs': { orgs: [...ORGS_OK.orgs, { ...ORGS_OK.orgs[0], id: 'o2', slug: 'beta', name: 'Beta' }] },
        'GET /api/v1/orgs/beta': orgAs('owner', 'beta'),
        'GET /api/v1/orgs/beta/run-requests/pending-count': { count: 0 },
        'GET /api/v1/orgs/beta/alerts': { alerts: [], next_cursor: '', total: 0 },
      });
      const { router } = renderAt('/o/acme/hosts');
      await waitFor(() => expect(document.title).toBe('(2) Pulsix'));
      await waitFor(() => expect(iconSvg()).toContain(ALERT_DOT));

      router.history.push('/o/beta/hosts');
      await waitFor(() => expect(document.title).toBe('Pulsix'));
      expect(svgIcon()?.getAttribute('href')).toBe('/favicon.svg');
    });
  });
});
