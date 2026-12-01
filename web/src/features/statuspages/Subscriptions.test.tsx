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
const settings = (over: Record<string, unknown> = {}) => ({ enabled: false, privacy_url: '', available: true, confirmed: 0, pending: 0, ...over });
const subscriber = { id: 's1', email: 'reader@example.com', state: 'confirmed', created_at: '2026-11-30T10:00:00Z', confirmed_at: '2026-11-30T10:05:00Z' };

function api(role: string, subs: unknown, extra: Record<string, unknown> = {}) {
  return {
    'GET /api/v1/orgs/acme': org(role),
    'GET /api/v1/orgs/acme/status-pages/p1': { page, address: { available: true, mode: 'path' }, label_defaults: { en: {}, de: {} } },
    'GET /api/v1/orgs/acme/status-pages/p1/sections': { sections: [] },
    'GET /api/v1/orgs/acme/status-pages/p1/components': { components: [] },
    'GET /api/v1/orgs/acme/status-pages/p1/preview': { overall: 'no_data', components: [] },
    'GET /api/v1/orgs/acme/status-pages/p1/domain': { target: '' },
    'GET /api/v1/orgs/acme/status-pages/p1/subscriptions': subs,
    ...extra,
  };
}

describe('Status page e-mail subscriptions (plan 5C-3)', () => {
  it('turns subscriptions on with a privacy link', async () => {
    const user = userEvent.setup();
    let current = settings();
    let sent: unknown;
    mockApi(
      api('operator', () => current, {
        'GET /api/v1/orgs/acme/status-pages/p1/subscribers': { subscribers: [] },
        'PUT /api/v1/orgs/acme/status-pages/p1/subscriptions': (req: MockRequest) => {
          sent = req.body;
          current = settings({ enabled: true, privacy_url: 'https://acme.example/privacy' });
          return current;
        },
      }),
    );
    renderRoutes(routes, '/o/acme/status-pages/p1');
    const toggle = await screen.findByRole('switch', { name: 'Visitors can subscribe by e-mail' });
    expect(toggle).not.toBeDisabled();
    await user.click(toggle);
    await user.type(screen.getByLabelText('Privacy link'), ' https://acme.example/privacy ');
    await user.click(screen.getByRole('button', { name: 'Save subscriptions' }));
    await waitFor(() => expect(sent).toEqual({ enabled: true, privacy_url: 'https://acme.example/privacy' }));
    expect(await screen.findByText('Nobody has subscribed yet.')).toBeInTheDocument();
  });

  it('says why subscriptions are not available', async () => {
    mockApi(
      api('operator', settings({ available: false, unavailable_reason: 'mail_not_configured' }), {
        'GET /api/v1/orgs/acme/status-pages/p1/subscribers': { subscribers: [] },
      }),
    );
    renderRoutes(routes, '/o/acme/status-pages/p1');
    expect(await screen.findByRole('switch', { name: 'Visitors can subscribe by e-mail' })).toBeDisabled();
    expect(screen.getByText(/no outgoing mail settings/)).toBeInTheDocument();
  });

  it('lists subscribers for operators and removes one after a confirmation', async () => {
    const user = userEvent.setup();
    let list = [subscriber, { id: 's2', email: 'new@example.com', state: 'pending', created_at: '2026-12-01T09:00:00Z' }];
    let removed = '';
    mockApi(
      api('operator', () => settings({ enabled: true, confirmed: list.filter((s) => s.state === 'confirmed').length, pending: 1 }), {
        'GET /api/v1/orgs/acme/status-pages/p1/subscribers': () => ({ subscribers: list }),
        'DELETE /api/v1/orgs/acme/status-pages/p1/subscribers/s1': () => {
          removed = 's1';
          list = list.filter((s) => s.id !== 's1');
          return settings({ enabled: true, pending: 1 });
        },
      }),
    );
    renderRoutes(routes, '/o/acme/status-pages/p1');
    expect(await screen.findByText('reader@example.com')).toBeInTheDocument();
    expect(screen.getByText('1 subscriber, 1 waiting for confirmation')).toBeInTheDocument();
    expect(screen.getByText('Waiting for confirmation')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Remove reader@example.com' }));
    expect(await acceptConfirm(user)).toMatch(/gets no more e-mail/);
    await waitFor(() => expect(removed).toBe('s1'));
    await waitFor(() => expect(screen.queryByText('reader@example.com')).not.toBeInTheDocument());
  });

  it('shows viewers the counts only', async () => {
    let listed = false;
    mockApi(
      api('viewer', settings({ enabled: true, confirmed: 3, pending: 0 }), {
        'GET /api/v1/orgs/acme/status-pages/p1/subscribers': () => ((listed = true), { subscribers: [subscriber] }),
      }),
    );
    renderRoutes(routes, '/o/acme/status-pages/p1');
    expect(await screen.findByText('3 subscribers, 0 waiting for confirmation')).toBeInTheDocument();
    expect(screen.getByRole('switch', { name: 'Visitors can subscribe by e-mail' })).toBeDisabled();
    expect(screen.queryByRole('button', { name: 'Save subscriptions' })).not.toBeInTheDocument();
    expect(screen.queryByText('reader@example.com')).not.toBeInTheDocument();
    expect(listed).toBe(false);
  });
});
