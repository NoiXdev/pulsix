import { describe, expect, it } from 'vitest';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { renderRoutes } from '../../test/renderRoutes.tsx';
import { chooseRowAction } from '../../test/wholeList.ts';
import { RotationsPage } from './RotationsPage.tsx';

// Creating and editing a rotation through its dialog, and adding and
// removing stand-ins below the list, with the failures each one shows.

const org = (role: string) => ({ org: { id: 'o', name: 'Acme', slug: 'acme', role, created_at: '' } });
const me = { user: { id: 'u1', email: 'a@acme.io', display_name: 'A' }, mfa_complete: true, mfa_enrolment_required: false, totp_confirmed: true, instance_admin: false };
const channel = (id: string, name: string) => ({ id, kind: 'webhook', name, enabled: true, revision: 1, created_at: '', updated_at: '' });
const channels = [channel('c1', 'Ops mail'), channel('c2', 'Pager'), channel('c3', 'Chat')];
const rotation = {
  id: 'rot1', name: 'Weekly', period_days: 7, anchor: '2026-01-05T09:00:00+01:00', timezone: 'Europe/Berlin', channels: ['c1', 'c2'],
  revision: 4, created_at: '', updated_at: '',
};
const failure = (status: number, detail: string) => new Response(JSON.stringify({ detail }), { status, headers: { 'Content-Type': 'application/json' } });

function setup(extra: Record<string, unknown> = {}, rotations: unknown[] = [rotation]) {
  mockApi({
    'GET /api/v1/auth/me': me,
    'GET /api/v1/auth/me/preferences': { density: 'standard', page_size: 25, lists: {} },
    'GET /api/v1/orgs/acme': org('admin'),
    'GET /api/v1/orgs/acme/oncall-rotations': { rotations },
    'GET /api/v1/orgs/acme/notification-channels': { channels, mail_available: true },
    'GET /api/v1/orgs/acme/oncall-rotations/rot1/shifts': { shifts: [] },
    'GET /api/v1/orgs/acme/oncall-rotations/rot1/exceptions': { exceptions: [] },
    ...extra,
  });
  return renderRoutes([{ path: '/settings/oncall', component: RotationsPage }], '/o/acme/settings/oncall');
}

describe('RotationsPage: the rotation dialog', () => {
  it('creates a rotation with an ordered channel cycle', async () => {
    const user = userEvent.setup();
    let posted: Record<string, unknown> | undefined;
    setup({ 'POST /api/v1/orgs/acme/oncall-rotations': (req: MockRequest) => ((posted = req.body as Record<string, unknown>), { rotation }) }, []);
    await user.click(await screen.findByRole('button', { name: /New rotation/ }));
    const dialog = await screen.findByRole('dialog', { name: 'New rotation' });
    expect(within(dialog).getByText('Add at least one channel.')).toBeInTheDocument();
    expect(within(dialog).getByRole('button', { name: 'Save' })).toBeDisabled();

    await user.type(within(dialog).getByLabelText('Name'), 'Night shift');
    const period = within(dialog).getByLabelText('Period (days)');
    await user.clear(period);
    await user.type(period, '14');
    const tz = within(dialog).getByLabelText('Timezone');
    await user.clear(tz);
    await user.type(tz, 'UTC');
    await user.click(within(dialog).getByRole('button', { name: 'Add Ops mail' }));
    await user.click(within(dialog).getByRole('button', { name: 'Add Pager' }));
    await user.click(within(dialog).getByRole('button', { name: 'Add Chat' }));
    // Every channel is in the cycle, so none is left to add.
    expect(within(dialog).queryByRole('button', { name: /^Add / })).not.toBeInTheDocument();
    expect(within(dialog).getByRole('button', { name: 'Move Ops mail up' })).toBeDisabled();
    expect(within(dialog).getByRole('button', { name: 'Move Chat down' })).toBeDisabled();
    await user.click(within(dialog).getByRole('button', { name: 'Move Chat up' }));
    await user.click(within(dialog).getByRole('button', { name: 'Move Ops mail down' }));
    await user.click(within(dialog).getByRole('button', { name: 'Remove Pager' }));
    expect(within(dialog).getByRole('button', { name: 'Add Pager' })).toBeInTheDocument();

    await user.click(within(dialog).getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(posted).toBeDefined());
    expect(posted).toMatchObject({ name: 'Night shift', period_days: 14, timezone: 'UTC', channels: ['c3', 'c1'] });
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'New rotation' })).not.toBeInTheDocument());
  });

  it('edits a rotation from its row menu, sending its revision, and shows a refused save', async () => {
    const user = userEvent.setup();
    const sent: Array<{ body: unknown; ifMatch: string | null }> = [];
    let refuse = true;
    setup({
      'PATCH /api/v1/orgs/acme/oncall-rotations/rot1': (req: MockRequest) => {
        sent.push({ body: req.body, ifMatch: req.headers.get('If-Match') });
        return refuse ? failure(412, 'the rotation was changed meanwhile') : { rotation };
      },
    });
    await chooseRowAction(user, 'Weekly', 'Edit');
    const dialog = await screen.findByRole('dialog', { name: 'Edit Weekly' });
    expect(within(dialog).getByLabelText('Name')).toHaveValue('Weekly');
    expect(within(dialog).getByLabelText('Timezone')).toHaveValue('Europe/Berlin');
    const period = within(dialog).getByLabelText('Period (days)');
    await user.clear(period);
    await user.type(period, '3');
    await user.click(within(dialog).getByRole('button', { name: 'Save' }));
    expect(await within(dialog).findByRole('alert')).toHaveTextContent('the rotation was changed meanwhile');
    refuse = false;
    await user.click(within(dialog).getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Edit Weekly' })).not.toBeInTheDocument());
    expect(sent[1]).toEqual({
      body: { name: 'Weekly', period_days: 3, anchor: '2026-01-05T08:00:00.000Z', timezone: 'Europe/Berlin', channels: ['c1', 'c2'] },
      ifMatch: '"4"',
    });
  });

  it('closes on Cancel without saving', async () => {
    const user = userEvent.setup();
    setup();
    await chooseRowAction(user, 'Weekly', 'Edit');
    const dialog = await screen.findByRole('dialog', { name: 'Edit Weekly' });
    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Edit Weekly' })).not.toBeInTheDocument());
  });
});

describe('RotationsPage: stand-ins', () => {
  const exception = { id: 'e1', rotation_id: 'rot1', channel_id: 'c2', starts_at: '2026-12-24T08:00:00Z', ends_at: '2026-12-27T08:00:00Z', note: 'Holidays', created_at: '' };

  it('lists a stand-in with its note and removes it', async () => {
    const user = userEvent.setup();
    let removed = '';
    setup({
      'GET /api/v1/orgs/acme/oncall-rotations/rot1/exceptions': { exceptions: [exception, { ...exception, id: 'e2', channel_id: 'c9999999-gone', note: undefined }] },
      'DELETE /api/v1/orgs/acme/oncall-rotations/rot1/exceptions/e1': (req: MockRequest) => ((removed = req.path), {}),
    });
    const roster = await screen.findByRole('region', { name: 'Weekly roster' });
    expect(await within(roster).findByText(/^Pager stands in .+ – .+Holidays$/)).toBeInTheDocument();
    // A channel that is gone is named by the start of its id.
    expect(within(roster).getByText(/^c9999999 stands in/)).toBeInTheDocument();
    await user.click(within(roster).getByRole('button', { name: 'Remove stand-in for Pager' }));
    await waitFor(() => expect(removed).toBe('/api/v1/orgs/acme/oncall-rotations/rot1/exceptions/e1'));
  });

  it('says when a stand-in could not be removed', async () => {
    const user = userEvent.setup();
    setup({
      'GET /api/v1/orgs/acme/oncall-rotations/rot1/exceptions': { exceptions: [exception] },
      'DELETE /api/v1/orgs/acme/oncall-rotations/rot1/exceptions/e1': () => failure(500, 'internal error'),
    });
    const roster = await screen.findByRole('region', { name: 'Weekly roster' });
    await user.click(await within(roster).findByRole('button', { name: 'Remove stand-in for Pager' }));
    expect(await screen.findByText('internal error')).toBeInTheDocument();
  });

  it('adds a stand-in with a trimmed note and closes the row', async () => {
    const user = userEvent.setup();
    let posted: Record<string, unknown> | undefined;
    setup({ 'POST /api/v1/orgs/acme/oncall-rotations/rot1/exceptions': (req: MockRequest) => ((posted = req.body as Record<string, unknown>), { exception }) });
    const roster = await screen.findByRole('region', { name: 'Weekly roster' });
    await user.click(within(roster).getByRole('button', { name: 'Add stand-in' }));
    await user.type(within(roster).getByLabelText('Note'), '  Holidays  ');
    await user.click(within(roster).getByRole('button', { name: 'Add' }));
    await waitFor(() => expect(posted).toMatchObject({ channel_id: 'c1', note: 'Holidays' }));
    expect(Date.parse(posted?.ends_at as string) - Date.parse(posted?.starts_at as string)).toBe(86_400_000);
    await waitFor(() => expect(within(roster).queryByLabelText('Note')).not.toBeInTheDocument());
  });

  it('keeps the row open and says why when a stand-in is refused', async () => {
    const user = userEvent.setup();
    let posted: Record<string, unknown> | undefined;
    setup({ 'POST /api/v1/orgs/acme/oncall-rotations/rot1/exceptions': (req: MockRequest) => ((posted = req.body as Record<string, unknown>), failure(400, 'the stand-in ends before it starts')) });
    const roster = await screen.findByRole('region', { name: 'Weekly roster' });
    await user.click(within(roster).getByRole('button', { name: 'Add stand-in' }));
    await user.click(within(roster).getByRole('button', { name: 'Add' }));
    expect(await screen.findByText('the stand-in ends before it starts')).toBeInTheDocument();
    // No note typed, so none is sent.
    expect(posted).not.toHaveProperty('note');
    expect(within(roster).getByLabelText('Note')).toBeInTheDocument();
  });
});
