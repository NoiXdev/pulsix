import { describe, expect, it } from 'vitest';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { renderRoutes } from '../../test/renderRoutes.tsx';
import { StatusPageEditor } from './StatusPageEditor.tsx';

const org = (role: string) => ({ org: { id: 'o', name: 'Acme', slug: 'acme', role, created_at: '' } });
const defaults = {
  en: { operational: 'Operational', degraded: 'Degraded performance', outage: 'Outage', maintenance: 'Under maintenance', no_data: 'No data', banner: 'All systems operational' },
  de: { operational: 'In Betrieb', degraded: 'Eingeschränkte Leistung', outage: 'Ausfall', maintenance: 'In Wartung', no_data: 'Keine Daten', banner: 'Alle Systeme in Betrieb' },
};
const page = (over: Record<string, unknown> = {}) => ({
  id: 'p1', slug: 'acme', name: 'Acme services', description: '', published: true, language: 'en', timezone: 'UTC',
  url: 'https://pulsix.example/status/acme', component_count: 0, created_at: '', updated_at: '2026-12-01T10:00:00Z',
  accent_color: '', accent_text: '', indexable: false, labels: { en: {}, de: {} }, logo_hash: '', ...over,
});
const routes = [{ path: '/status-pages/$id', component: StatusPageEditor }];

function api(role: string, p = page(), extra: Record<string, unknown> = {}) {
  return {
    'GET /api/v1/orgs/acme': org(role),
    'GET /api/v1/orgs/acme/status-pages/p1': { page: p, address: { available: true, mode: 'path' }, label_defaults: defaults },
    'GET /api/v1/orgs/acme/status-pages/p1/sections': { sections: [] },
    'GET /api/v1/orgs/acme/status-pages/p1/components': { components: [] },
    'GET /api/v1/orgs/acme/status-pages/p1/preview': { overall: 'no_data', components: [] },
    ...extra,
  };
}

describe('Status page appearance (plan 5C-1)', () => {
  it('previews the header live and saves accent, indexing and labels', async () => {
    const user = userEvent.setup();
    let sent: unknown;
    mockApi(
      api('operator', page(), {
        'PUT /api/v1/orgs/acme/status-pages/p1/appearance': (req: MockRequest) => (
          (sent = req.body), { page: page({ accent_color: '#ffd400' }), address: { available: true, mode: 'path' }, label_defaults: defaults }
        ),
      }),
    );
    renderRoutes(routes, '/o/acme/status-pages/p1');
    const preview = await screen.findByTestId('status-header-preview');
    expect(within(preview).getByText('All systems operational')).toBeInTheDocument();

    const accent = screen.getByLabelText('Accent colour');
    await user.type(accent, '#FFD400');
    expect(screen.getByText('Black text on this colour')).toBeInTheDocument();
    const band = within(preview).getByText('Acme services').parentElement!;
    expect(band.style.backgroundColor).toBe('rgb(255, 212, 0)');
    expect(band.style.color).toBe('rgb(0, 0, 0)');

    expect(screen.getByLabelText('Outage (EN)')).toHaveAttribute('placeholder', 'Outage');
    expect(screen.getByLabelText('Outage (DE)')).toHaveAttribute('placeholder', 'Ausfall');
    await user.type(screen.getByLabelText('Outage (EN)'), ' Down ');
    await user.type(screen.getByLabelText('Banner when all is well (EN)'), 'Fine');
    expect(within(preview).getByText('Fine')).toBeInTheDocument();
    await user.click(screen.getByRole('switch', { name: 'Let search engines index this page' }));
    await user.click(screen.getByRole('button', { name: 'Save appearance' }));
    await waitFor(() =>
      expect(sent).toEqual({ accent_color: '#ffd400', indexable: true, labels: { en: { outage: 'Down', banner: 'Fine' }, de: {} } }),
    );
  });

  it('refuses an accent that is not six hex digits', async () => {
    const user = userEvent.setup();
    mockApi(api('operator'));
    renderRoutes(routes, '/o/acme/status-pages/p1');
    await user.type(await screen.findByLabelText('Accent colour'), 'teal');
    expect(screen.getAllByText('Use six hex digits, such as #1a7f5a.').length).toBeGreaterThan(0);
    expect(screen.getByRole('button', { name: 'Save appearance' })).toBeDisabled();
  });

  it('uploads, shows and removes the logo', async () => {
    const user = userEvent.setup();
    let uploaded: unknown;
    let removed = false;
    mockApi(
      api('operator', page({ logo_hash: 'a'.repeat(64) }), {
        'GET /api/v1/orgs/acme/status-pages/p1/logo': { data: 'iVBORw0KGgo=', width: 1, height: 1, sha256: 'a'.repeat(64) },
        'PUT /api/v1/orgs/acme/status-pages/p1/logo': (req: MockRequest) => ((uploaded = req.body), { page: page({ logo_hash: 'b'.repeat(64) }), address: { available: true, mode: 'path' } }),
        'DELETE /api/v1/orgs/acme/status-pages/p1/logo': () => ((removed = true), { page: page(), address: { available: true, mode: 'path' } }),
      }),
    );
    renderRoutes(routes, '/o/acme/status-pages/p1');
    const preview = await screen.findByTestId('status-header-preview');
    // The thumbnail is named; the preview's logo is decorative beside the
    // name, as on the public page (fix round 1, concern 4).
    await waitFor(() => expect(screen.getByRole('img', { name: 'Logo' })).toHaveAttribute('src', 'data:image/png;base64,iVBORw0KGgo='));
    const decorative = preview.querySelector('img');
    expect(decorative).toHaveAttribute('alt', '');
    expect(decorative).toHaveAttribute('src', 'data:image/png;base64,iVBORw0KGgo=');

    const file = new File([new Uint8Array([0x89, 0x50, 0x4e, 0x47])], 'logo.png', { type: 'image/png' });
    await user.upload(screen.getByLabelText('Upload logo'), file);
    await waitFor(() => expect(uploaded).toEqual({ data: 'iVBORw==' }));

    const big = new File([new Uint8Array(256 * 1024 + 1)], 'big.png', { type: 'image/png' });
    await user.upload(screen.getByLabelText('Upload logo'), big);
    expect(await screen.findByText('The file is larger than 256 KB.')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Remove logo' }));
    await waitFor(() => expect(removed).toBe(true));
  });

  it('keeps unsaved general edits across a logo upload and an appearance save (fix round 1, finding 2)', async () => {
    const user = userEvent.setup();
    let current = page();
    const answer = () => ({ page: current, address: { available: true, mode: 'path' }, label_defaults: defaults });
    mockApi(
      api('operator', page(), {
        'GET /api/v1/orgs/acme/status-pages/p1': () => answer(),
        'GET /api/v1/orgs/acme/status-pages/p1/logo': { data: 'iVBORw0KGgo=', width: 1, height: 1, sha256: 'b'.repeat(64) },
        'PUT /api/v1/orgs/acme/status-pages/p1/logo': () => ((current = page({ logo_hash: 'b'.repeat(64), updated_at: '2026-12-01T11:00:00Z' })), answer()),
        'PUT /api/v1/orgs/acme/status-pages/p1/appearance': () => (
          (current = { ...current, accent_color: '#ffd400', updated_at: '2026-12-01T12:00:00Z' }), answer()
        ),
      }),
    );
    renderRoutes(routes, '/o/acme/status-pages/p1');
    const name = await screen.findByLabelText('Name');
    await user.clear(name);
    await user.type(name, 'Renamed but unsaved');

    await user.upload(screen.getByLabelText('Upload logo'), new File([new Uint8Array([0x89, 0x50])], 'l.png', { type: 'image/png' }));
    await waitFor(() => expect(screen.getByRole('button', { name: 'Replace logo' })).toBeInTheDocument());
    expect(screen.getByLabelText('Name')).toHaveValue('Renamed but unsaved');

    await user.type(screen.getByLabelText('Accent colour'), '#ffd400');
    await user.click(screen.getByRole('button', { name: 'Save appearance' }));
    await waitFor(() => expect(screen.getByLabelText('Accent colour')).toHaveValue('#ffd400'));
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Save appearance' })).toBeEnabled());
    expect(screen.getByLabelText('Name')).toHaveValue('Renamed but unsaved');
  });

  it('is read-only for a viewer', async () => {
    mockApi(api('viewer'));
    renderRoutes(routes, '/o/acme/status-pages/p1');
    expect(await screen.findByLabelText('Accent colour')).toBeDisabled();
    expect(screen.queryByRole('button', { name: 'Save appearance' })).not.toBeInTheDocument();
    expect(screen.queryByLabelText('Upload logo')).not.toBeInTheDocument();
  });

  it('reads German', async () => {
    mockApi(api('operator', page({ language: 'de' })));
    renderRoutes(routes, '/o/acme/status-pages/p1', undefined, 'de');
    expect(await screen.findByRole('heading', { name: 'Erscheinungsbild' })).toBeInTheDocument();
    expect(within(screen.getByTestId('status-header-preview')).getByText('Alle Systeme in Betrieb')).toBeInTheDocument();
  });
});
