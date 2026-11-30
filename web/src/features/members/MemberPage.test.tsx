import { describe, expect, it } from 'vitest';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { mockApi, type MockRequest, type MockRoute } from '../../test/mockApi.ts';
import { ADMIN, renderRoutes } from '../../test/renderRoutes.tsx';
import { pickOption } from '../../test/pickOption.ts';
import { useMe } from '../../api/hooks/useMe.ts';
import { accountDetail } from '../users/testFixtures.ts';
import type { Locale } from '../../i18n/types.ts';
import { MemberPage } from './MemberPage.tsx';
import { acceptConfirm, declineConfirm } from '../../test/confirmDialog.ts';

const MEMBERS = {
  members: [
    { user_id: 'u1', display_name: 'Ada', email: 'admin@acme.io', role: 'owner', created_at: '2026-01-01T00:00:00Z' },
    { user_id: 'u2', display_name: 'Sara K.', email: 'sara@acme.io', role: 'viewer', created_at: '2026-02-01T00:00:00Z' },
  ],
};

const org = (role: string) => ({ org: { id: 'o1', name: 'Acme', slug: 'acme', role, created_at: '2026-01-01T00:00:00Z' } });

/** Shows who the session is, from the same query the page reads, so a test
 * can wait for that answer on screen before it counts what it leaves out. */
function SessionAnswered() {
  const me = useMe();
  return me.data ? <p>{`session: ${me.data.instance_admin ? 'instance admin' : 'member'}`}</p> : null;
}

function render(opts: { role: string; instanceAdmin: boolean }, routes: Record<string, MockRoute> = {}, locale?: Locale) {
  const adminCalls: string[] = [];
  mockApi({
    'GET /api/v1/auth/me': { ...ADMIN, instance_admin: opts.instanceAdmin },
    'GET /api/v1/orgs/acme': org(opts.role),
    'GET /api/v1/orgs/acme/members': MEMBERS,
    'GET /api/v1/auth/password/reset-available': { available: true },
    'GET /api/v1/admin/users/u2': (req: MockRequest) => {
      adminCalls.push(req.path);
      return { user: accountDetail() };
    },
    ...routes,
  });
  const router = renderRoutes(
    [
      {
        path: '/settings/members/$userId',
        component: () => (
          <>
            <MemberPage />
            <SessionAnswered />
          </>
        ),
      },
      { path: '/settings/members', component: () => <div>members list</div> },
    ],
    '/o/acme/settings/members/u2',
    undefined,
    locale,
  );
  return { router, adminCalls };
}

describe('MemberPage', () => {
  it('shows an organization admin the role controls and no account sections', async () => {
    const { adminCalls } = render({ role: 'admin', instanceAdmin: false });

    expect(await screen.findByRole('heading', { level: 1, name: 'Sara K.' })).toBeInTheDocument();
    expect(await screen.findByLabelText('Role in this organization')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Change role' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Remove from organization' })).toBeInTheDocument();
    // The session has answered (not an instance admin) before the absences count.
    expect(await screen.findByText('session: member')).toBeInTheDocument();
    expect(screen.queryByRole('region', { name: 'Sign-in' })).not.toBeInTheDocument();
    expect(screen.queryByRole('region', { name: 'Actions' })).not.toBeInTheDocument();
    expect(adminCalls).toEqual([]);
  });

  it('lays the page out as cards, not a sidebar: account facts, role with its own save bar, danger zone', async () => {
    const user = userEvent.setup();
    render({ role: 'admin', instanceAdmin: false });

    const account = await screen.findByRole('region', { name: 'Account' });
    expect(within(account).getByText('sara@acme.io')).toBeInTheDocument();
    expect(within(account).getByText('active')).toBeInTheDocument();
    expect(screen.queryByRole('navigation', { name: 'Sections' })).not.toBeInTheDocument();

    const role = screen.getByRole('region', { name: 'Role' });
    expect(within(role).getByLabelText('Role in this organization')).toBeInTheDocument();
    expect(within(role).getByRole('button', { name: 'Change role' })).toBeDisabled();
    await pickOption(screen, 'Role in this organization', 'Operator');
    expect(within(role).getByRole('button', { name: 'Change role' })).toBeEnabled();
    await user.click(within(role).getByRole('button', { name: 'Discard' }));
    expect(within(role).getByRole('button', { name: 'Change role' })).toBeDisabled();

    const danger = screen.getByRole('region', { name: 'Danger zone' });
    expect(within(danger).getByRole('button', { name: 'Remove from organization' })).toBeInTheDocument();
    expect(within(role).queryByRole('button', { name: 'Remove from organization' })).not.toBeInTheDocument();
  });

  it('puts the account\'s destructive actions and the removal together in one danger zone for an instance admin', async () => {
    render({ role: 'owner', instanceAdmin: true });

    await screen.findByRole('button', { name: 'Deactivate account' });
    const danger = screen.getByRole('region', { name: 'Danger zone' });
    expect(within(danger).getByRole('button', { name: 'Deactivate account' })).toBeInTheDocument();
    expect(within(danger).getByRole('button', { name: 'Reset second factor' })).toBeInTheDocument();
    expect(within(danger).getByRole('button', { name: 'Remove from organization' })).toBeInTheDocument();
    const actions = screen.getByRole('region', { name: 'Actions' });
    expect(within(actions).getByRole('button', { name: 'Set temporary password' })).toBeInTheDocument();
    expect(within(actions).queryByRole('button', { name: 'Deactivate account' })).not.toBeInTheDocument();
    expect(screen.getAllByRole('region', { name: 'Danger zone' })).toHaveLength(1);
  });

  it('shows an instance admin the role controls and the account sections', async () => {
    render({ role: 'owner', instanceAdmin: true });

    expect(await screen.findByRole('region', { name: 'Sign-in' })).toBeInTheDocument();
    expect(screen.getByRole('region', { name: 'Actions' })).toBeInTheDocument();
    expect(await screen.findByRole('button', { name: 'Set temporary password' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Change role' })).toBeInTheDocument();
  });

  it('offers all four roles by their names, Owner included', async () => {
    const user = userEvent.setup();
    render({ role: 'owner', instanceAdmin: false });

    await user.click(await screen.findByLabelText('Role in this organization'));
    expect(screen.getAllByRole('option').map((o) => o.getAttribute('data-label'))).toEqual([
      'Viewer',
      'Operator',
      'Admin',
      'Owner',
    ]);
  });

  it('shows a viewer the role without controls', async () => {
    render({ role: 'viewer', instanceAdmin: false });

    expect(await screen.findByText('Only owners and admins can change roles or remove members.')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Change role' })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Remove from organization' })).not.toBeInTheDocument();
  });

  it('changes the role', async () => {
    const user = userEvent.setup();
    let changedTo: string | undefined;
    render(
      { role: 'admin', instanceAdmin: false },
      {
        'PATCH /api/v1/orgs/acme/members/u2': (req: MockRequest) => {
          changedTo = (req.body as { role: string }).role;
          return {};
        },
      },
    );

    await screen.findByLabelText('Role in this organization');
    await pickOption(screen, 'Role in this organization', 'Operator');
    await user.click(screen.getByRole('button', { name: 'Change role' }));

    expect(await screen.findByText('Role updated to Operator')).toBeInTheDocument();
    expect(changedTo).toBe('operator');
  });

  it('names the role in German on the badge of a read-only view', async () => {
    render({ role: 'viewer', instanceAdmin: false }, {}, 'de');
    expect(await screen.findByText('Betrachter')).toBeInTheDocument();
    expect(screen.queryByText('viewer')).not.toBeInTheDocument();
    expect(screen.getByText('Nur Inhaber und Admins können Rollen ändern oder Mitglieder entfernen.')).toBeInTheDocument();
  });

  it('confirms a role change by the role\'s German name', async () => {
    const user = userEvent.setup();
    render({ role: 'admin', instanceAdmin: false }, { 'PATCH /api/v1/orgs/acme/members/u2': {} }, 'de');

    await screen.findByLabelText('Rolle in dieser Organisation');
    await pickOption(screen, 'Rolle in dieser Organisation', 'Inhaber');
    await user.click(screen.getByRole('button', { name: 'Rolle ändern' }));

    expect(await screen.findByText('Rolle auf Inhaber geändert')).toBeInTheDocument();
  });

  it('shows the server\'s reason when a role change is refused', async () => {
    const user = userEvent.setup();
    render(
      { role: 'admin', instanceAdmin: false },
      {
        'PATCH /api/v1/orgs/acme/members/u2': () =>
          new Response(JSON.stringify({ detail: 'organization needs at least one owner' }), { status: 409 }),
      },
    );

    await screen.findByLabelText('Role in this organization');
    await pickOption(screen, 'Role in this organization', 'Operator');
    await user.click(screen.getByRole('button', { name: 'Change role' }));

    expect(await screen.findByText('organization needs at least one owner')).toBeInTheDocument();
  });

  it('removes the member after confirmation and returns to the list', async () => {
    const user = userEvent.setup();
    let removed = false;
    const { router } = render(
      { role: 'admin', instanceAdmin: false },
      {
        'DELETE /api/v1/orgs/acme/members/u2': () => {
          removed = true;
          return {};
        },
      },
    );

    await user.click(await screen.findByRole('button', { name: 'Remove from organization' }));
    await acceptConfirm(user);

    expect(await screen.findByText('members list')).toBeInTheDocument();
    expect(removed).toBe(true);
    await waitFor(() => expect(router.state.location.pathname).toBe('/o/acme/settings/members'));
  });

  it('describes the account cards while the account loads', async () => {
    render({ role: 'owner', instanceAdmin: true }, { 'GET /api/v1/admin/users/u2': () => new Promise(() => {}) });
    const signIn = await screen.findByRole('region', { name: 'Sign-in' });
    expect(within(signIn).getByText('How this account signs in and where it is signed in right now.')).toBeInTheDocument();
    const actions = screen.getByRole('region', { name: 'Actions' });
    expect(within(actions).getByText('Help this person get back into their account.')).toBeInTheDocument();
  });

  it('removes a member with an unsaved role draft without asking to leave', async () => {
    const user = userEvent.setup();
    const { router } = render({ role: 'admin', instanceAdmin: false }, { 'DELETE /api/v1/orgs/acme/members/u2': () => ({}) });

    await screen.findByLabelText('Role in this organization');
    await pickOption(screen, 'Role in this organization', 'Operator');
    expect(screen.getByRole('button', { name: 'Change role' })).toBeEnabled();
    await user.click(screen.getByRole('button', { name: 'Remove from organization' }));
    await acceptConfirm(user);

    expect(await screen.findByText('members list')).toBeInTheDocument();
    expect(screen.queryByText('Leave this page? Your unsaved changes will be lost.')).not.toBeInTheDocument();
    await waitFor(() => expect(router.state.location.pathname).toBe('/o/acme/settings/members'));
  });

  it('still asks before leaving with an unsaved role draft', async () => {
    const user = userEvent.setup();
    const { router } = render({ role: 'admin', instanceAdmin: false });
    await screen.findByLabelText('Role in this organization');
    await pickOption(screen, 'Role in this organization', 'Operator');
    void router.navigate({ to: '/o/$org/settings/members', params: { org: 'acme' } });
    expect(await declineConfirm(user)).toBe('Leave this page? Your unsaved changes will be lost.');
    expect(screen.getByRole('heading', { level: 1, name: 'Sara K.' })).toBeInTheDocument();
  });

  it('shows the extra permissions as checkboxes and saves the new set', async () => {
    const user = userEvent.setup();
    let sent: unknown;
    render(
      { role: 'admin', instanceAdmin: false },
      {
        'PUT /api/v1/orgs/acme/members/u2/extra-permissions': (req: MockRequest) => {
          sent = req.body;
          return { extra_permissions: ['devices.approve'] };
        },
      },
    );

    const extras = await screen.findByRole('region', { name: 'Extra permissions' });
    const approve = within(extras).getByRole('checkbox', { name: 'Approve devices' });
    expect(approve).not.toBeChecked();
    expect(within(extras).getByRole('button', { name: 'Save permissions' })).toBeDisabled();
    await user.click(approve);
    await user.click(within(extras).getByRole('button', { name: 'Save permissions' }));

    expect(await screen.findByText('Extra permissions saved')).toBeInTheDocument();
    expect(sent).toEqual({ extra_permissions: ['devices.approve'] });
  });

  it('removes an extra permission the member holds', async () => {
    const user = userEvent.setup();
    let sent: unknown;
    const held = {
      members: [MEMBERS.members[0], { ...MEMBERS.members[1], extra_permissions: ['devices.approve'] }],
    };
    render(
      { role: 'admin', instanceAdmin: false },
      {
        'GET /api/v1/orgs/acme/members': held,
        'PUT /api/v1/orgs/acme/members/u2/extra-permissions': (req: MockRequest) => {
          sent = req.body;
          return { extra_permissions: [] };
        },
      },
    );

    const extras = await screen.findByRole('region', { name: 'Extra permissions' });
    const approve = within(extras).getByRole('checkbox', { name: 'Approve devices' });
    expect(approve).toBeChecked();
    await user.click(approve);
    await user.click(within(extras).getByRole('button', { name: 'Save permissions' }));

    expect(await screen.findByText('Extra permissions saved')).toBeInTheDocument();
    expect(sent).toEqual({ extra_permissions: [] });
  });

  it('shows the server\'s reason when saving extra permissions is refused', async () => {
    const user = userEvent.setup();
    render(
      { role: 'admin', instanceAdmin: false },
      {
        'PUT /api/v1/orgs/acme/members/u2/extra-permissions': () =>
          new Response(JSON.stringify({ detail: 'not a member of this organization' }), { status: 404 }),
      },
    );

    const extras = await screen.findByRole('region', { name: 'Extra permissions' });
    await user.click(within(extras).getByRole('checkbox', { name: 'Approve devices' }));
    await user.click(within(extras).getByRole('button', { name: 'Save permissions' }));
    expect(await screen.findByText('not a member of this organization')).toBeInTheDocument();
  });

  it('shows a viewer the extra permissions without controls', async () => {
    const held = {
      members: [MEMBERS.members[0], { ...MEMBERS.members[1], extra_permissions: ['devices.approve'] }],
    };
    render({ role: 'viewer', instanceAdmin: false }, { 'GET /api/v1/orgs/acme/members': held });

    const extras = await screen.findByRole('region', { name: 'Extra permissions' });
    expect(within(extras).getByText('Approve devices')).toBeInTheDocument();
    expect(within(extras).queryByRole('checkbox')).not.toBeInTheDocument();
    expect(within(extras).getByText('Only owners and admins can change extra permissions.')).toBeInTheDocument();
  });

  it('says so when a read-only member has no extra permissions', async () => {
    render({ role: 'viewer', instanceAdmin: false });
    const extras = await screen.findByRole('region', { name: 'Extra permissions' });
    expect(within(extras).getByText('None')).toBeInTheDocument();
  });

  it('names the extra permissions in German', async () => {
    render({ role: 'admin', instanceAdmin: false }, {}, 'de');
    const extras = await screen.findByRole('region', { name: 'Zusätzliche Berechtigungen' });
    expect(within(extras).getByRole('checkbox', { name: 'Geräte freigeben' })).toBeInTheDocument();
  });

  it('asks before leaving with an unsaved extra permissions draft', async () => {
    const user = userEvent.setup();
    const { router } = render({ role: 'admin', instanceAdmin: false });
    const extras = await screen.findByRole('region', { name: 'Extra permissions' });
    await user.click(within(extras).getByRole('checkbox', { name: 'Approve devices' }));
    void router.navigate({ to: '/o/$org/settings/members', params: { org: 'acme' } });
    expect(await declineConfirm(user)).toBe('Leave this page? Your unsaved changes will be lost.');
  });

  it('ticks and disables an extra permission the member\'s role already holds, saying why', async () => {
    const operator = { members: [MEMBERS.members[0], { ...MEMBERS.members[1], role: 'operator' }] };
    render({ role: 'admin', instanceAdmin: false }, { 'GET /api/v1/orgs/acme/members': operator });

    const extras = await screen.findByRole('region', { name: 'Extra permissions' });
    const approve = within(extras).getByRole('checkbox', { name: 'Approve devices' });
    expect(approve).toBeChecked();
    expect(approve).toBeDisabled();
    expect(approve).toHaveAccessibleDescription(expect.stringContaining('Included in the Operator role'));
    expect(within(extras).getByRole('button', { name: 'Save permissions' })).toBeDisabled();
  });

  it('says the member does not exist when the id is not in this organization', async () => {
    mockApi({
      'GET /api/v1/auth/me': ADMIN,
      'GET /api/v1/orgs/acme': org('admin'),
      'GET /api/v1/orgs/acme/members': MEMBERS,
    });
    renderRoutes([{ path: '/settings/members/$userId', component: MemberPage }], '/o/acme/settings/members/u7');
    expect(await screen.findByText('Not found')).toBeInTheDocument();
  });
});
