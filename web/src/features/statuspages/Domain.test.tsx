import { describe, expect, it } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { renderRoutes } from '../../test/renderRoutes.tsx';
import { acceptConfirm } from '../../test/confirmDialog.ts';
import { StatusPageEditor } from './StatusPageEditor.tsx';

const org = (role: string) => ({ org: { id: 'o', name: 'Acme', slug: 'acme', role, created_at: '' } });
const page = {
  id: 'p1', slug: 'acme', name: 'Acme services', description: '', published: true, language: 'en', timezone: 'UTC',
  url: 'https://pulsix.example/status/acme', component_count: 0, created_at: '', updated_at: '2026-12-01T10:00:00Z',
  accent_color: '', accent_text: '', indexable: false, labels: { en: {}, de: {} }, logo_hash: '',
};
const routes = [{ path: '/status-pages/$id', component: StatusPageEditor }];
const claim = (over: Record<string, unknown> = {}) => ({
  domain: 'status.acme.example', state: 'pending', txt_name: '_pulsix-status.status.acme.example', txt_value: 'abcdefghijklmnopqrstuvwxyz',
  failures: 0, ...over,
});

function api(role: string, domain: unknown, extra: Record<string, unknown> = {}) {
  return {
    'GET /api/v1/orgs/acme': org(role),
    'GET /api/v1/orgs/acme/status-pages/p1': { page, address: { available: true, mode: 'path' }, label_defaults: { en: {}, de: {} } },
    'GET /api/v1/orgs/acme/status-pages/p1/sections': { sections: [] },
    'GET /api/v1/orgs/acme/status-pages/p1/components': { components: [] },
    'GET /api/v1/orgs/acme/status-pages/p1/preview': { overall: 'no_data', components: [] },
    'GET /api/v1/orgs/acme/status-pages/p1/domain': domain,
    ...extra,
  };
}

describe('Status page custom domain (plan 5C-2)', () => {
  it('sets a domain and shows the records to create', async () => {
    const user = userEvent.setup();
    let current: unknown = { target: 'status.pulsix.example' };
    let sent: unknown;
    mockApi(
      api('operator', () => current, {
        'PUT /api/v1/orgs/acme/status-pages/p1/domain': (req: MockRequest) => {
          sent = req.body;
          current = { domain: claim(), target: 'status.pulsix.example' };
          return current;
        },
      }),
    );
    renderRoutes(routes, '/o/acme/status-pages/p1');
    expect(await screen.findByText('No custom domain.')).toBeInTheDocument();
    await user.type(screen.getByLabelText('Domain'), 'Status.Acme.Example');
    await user.click(screen.getByRole('button', { name: 'Save domain' }));
    await waitFor(() => expect(sent).toEqual({ domain: 'Status.Acme.Example' }));
    expect(await screen.findByText('Waiting for verification')).toBeInTheDocument();
    expect(screen.getByText('_pulsix-status.status.acme.example')).toBeInTheDocument();
    expect(screen.getByText('abcdefghijklmnopqrstuvwxyz')).toBeInTheDocument();
    expect(screen.getByText(/CNAME record from the domain to status\.pulsix\.example/)).toBeInTheDocument();
    expect(screen.getByText(/reverse proxy/)).toBeInTheDocument();
    expect(screen.getByText('Not checked yet.')).toBeInTheDocument();
  });

  it('verifies now and says what the check found', async () => {
    const user = userEvent.setup();
    let current: unknown = { domain: claim(), target: 'status.pulsix.example' };
    mockApi(
      api('operator', () => current, {
        'POST /api/v1/orgs/acme/status-pages/p1/domain/verify': () => {
          current = { domain: claim({ state: 'verified', last_result: 'ok', checked_at: '2026-12-01T10:00:00Z', verified_at: '2026-12-01T10:00:00Z' }), target: 'status.pulsix.example' };
          return current;
        },
      }),
    );
    renderRoutes(routes, '/o/acme/status-pages/p1');
    await user.click(await screen.findByRole('button', { name: 'Verify now' }));
    expect(await screen.findByText('Verified')).toBeInTheDocument();
    expect(screen.getByText(/Record found/)).toBeInTheDocument();
  });

  it('explains a failing and a lost domain', async () => {
    mockApi(api('viewer', { domain: claim({ state: 'unverified', last_result: 'not_found', checked_at: '2026-12-01T10:00:00Z', failures: 4 }), target: '' }));
    renderRoutes(routes, '/o/acme/status-pages/p1');
    expect(await screen.findByText('No longer verified')).toBeInTheDocument();
    expect(screen.getByText(/three checks over at least 24 hours/)).toBeInTheDocument();
    expect(screen.getByText(/No record found/)).toBeInTheDocument();
    expect(screen.getByText(/Ask your administrator/)).toBeInTheDocument();
    // A viewer reads, but cannot change anything.
    expect(screen.queryByLabelText('Domain')).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Verify now' })).not.toBeInTheDocument();
  });

  it('removes the domain after a confirmation', async () => {
    const user = userEvent.setup();
    let current: unknown = { domain: claim({ state: 'verified' }), target: 'status.pulsix.example' };
    let removed = false;
    mockApi(
      api('operator', () => current, {
        'DELETE /api/v1/orgs/acme/status-pages/p1/domain': () => {
          removed = true;
          current = { target: 'status.pulsix.example' };
          return current;
        },
      }),
    );
    renderRoutes(routes, '/o/acme/status-pages/p1');
    await user.click(await screen.findByRole('button', { name: 'Remove domain' }));
    expect(await acceptConfirm(user)).toMatch(/stops answering there at once/);
    await waitFor(() => expect(removed).toBe(true));
    expect(await screen.findByText('No custom domain.')).toBeInTheDocument();
  });

  it('asks before replacing a domain', async () => {
    const user = userEvent.setup();
    let sent: unknown;
    mockApi(
      api('operator', { domain: claim({ state: 'verified' }), target: 'x' }, {
        'PUT /api/v1/orgs/acme/status-pages/p1/domain': (req: MockRequest) => ((sent = req.body), { domain: claim({ domain: 'www.acme.example' }), target: 'x' }),
      }),
    );
    renderRoutes(routes, '/o/acme/status-pages/p1');
    const field = await screen.findByLabelText('Domain');
    await user.clear(field);
    await user.type(field, 'www.acme.example');
    await user.click(screen.getByRole('button', { name: 'Change domain' }));
    expect(await acceptConfirm(user)).toMatch(/status\.acme\.example stops answering at once/);
    await waitFor(() => expect(sent).toEqual({ domain: 'www.acme.example' }));
  });
});
