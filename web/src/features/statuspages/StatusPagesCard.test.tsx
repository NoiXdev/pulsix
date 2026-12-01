import { describe, expect, it } from 'vitest';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { renderRoutes } from '../../test/renderRoutes.tsx';
import { acceptConfirm } from '../../test/confirmDialog.ts';
import { pickOption } from '../../test/pickOption.ts';
import { StatusPagesCard, type StatusCardTarget } from './StatusPagesCard.tsx';

const placement = {
  component: { id: 'c1', page_id: 'p1', display_name: 'Website', description: '', position: 0, target: { kind: 'host', host_id: 'h1' } },
  page_name: 'Acme services',
  section_title: 'Web',
};

function renderCard(target: StatusCardTarget, canWrite: boolean) {
  renderRoutes([{ path: '/hosts/$id', component: () => <StatusPagesCard org="acme" target={target} canWrite={canWrite} /> }], '/o/acme/hosts/h1');
}

describe('StatusPagesCard', () => {
  it('lists where a host appears, read-only without write', async () => {
    let asked = '';
    mockApi({ 'GET /api/v1/orgs/acme/status-components': (req: MockRequest) => ((asked = req.search.toString()), { components: [placement] }) });
    renderCard({ kind: 'host', hostId: 'h1' }, false);
    const card = await screen.findByRole('region', { name: 'Status pages' });
    expect(await within(card).findByRole('link', { name: 'Acme services' })).toBeInTheDocument();
    expect(within(card).getByText('Web')).toBeInTheDocument();
    expect(within(card).getByText('Website')).toBeInTheDocument();
    expect(asked).toBe('host_id=h1');
    expect(within(card).queryByRole('button')).not.toBeInTheDocument();
  });

  it('shows a group on a page with a typed display name', async () => {
    const user = userEvent.setup();
    let posted: unknown;
    mockApi({
      'GET /api/v1/orgs/acme/status-components': { components: [] },
      'GET /api/v1/orgs/acme/status-pages': { pages: [{ id: 'p1', name: 'Acme services', slug: 'acme', url: '', published: false, component_count: 0 }], address: { available: true, mode: 'path' } },
      'GET /api/v1/orgs/acme/status-pages/p1/sections': { sections: [] },
      'POST /api/v1/orgs/acme/status-pages/p1/components': (req: MockRequest) => ((posted = req.body), { component: placement.component }),
    });
    renderCard({ kind: 'group', groupId: 'g1' }, true);
    const card = await screen.findByRole('region', { name: 'Status pages' });
    expect(await within(card).findByText('Not shown on any status page.')).toBeInTheDocument();
    await user.click(within(card).getByRole('button', { name: /Show on status page/ }));
    const dialog = await screen.findByRole('dialog', { name: 'Show on status page' });
    // The display name starts empty: no internal name reaches a public page
    // unless somebody types it.
    expect(within(dialog).getByLabelText('Display name')).toHaveValue('');
    await pickOption(within(dialog), 'Status page', 'Acme services');
    await user.type(within(dialog).getByLabelText('Display name'), 'Web tier');
    await user.click(within(dialog).getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(posted).toEqual({ display_name: 'Web tier', section_id: '', target: { kind: 'group', group_id: 'g1' } }));
  });

  it('removes a component after asking', async () => {
    const user = userEvent.setup();
    let deleted = '';
    mockApi({
      'GET /api/v1/orgs/acme/status-components': { components: [placement] },
      'DELETE /api/v1/orgs/acme/status-pages/p1/components/c1': (req: MockRequest) => ((deleted = req.path), {}),
    });
    renderCard({ kind: 'group', groupId: 'g1' }, true);
    const card = await screen.findByRole('region', { name: 'Status pages' });
    await user.click(await within(card).findByRole('button', { name: 'Remove' }));
    expect(await acceptConfirm(user)).toBe('Remove Website from the status page Acme services?');
    await waitFor(() => expect(deleted).toBe('/api/v1/orgs/acme/status-pages/p1/components/c1'));
  });

  it('offers nothing to add for a client device', async () => {
    mockApi({ 'GET /api/v1/orgs/acme/status-components': { components: [] } });
    renderCard({ kind: 'host', hostId: 'h1', client: true }, true);
    const card = await screen.findByRole('region', { name: 'Status pages' });
    expect(await within(card).findByText(/only servers count/)).toBeInTheDocument();
    expect(within(card).queryByRole('button', { name: /Show on status page/ })).not.toBeInTheDocument();
  });
});
