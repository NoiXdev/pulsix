import { describe, expect, it } from 'vitest';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { mockApi, type MockRequest } from '../../../test/mockApi.ts';
import { renderRoutes } from '../../../test/renderRoutes.tsx';
import { acceptConfirm } from '../../../test/confirmDialog.ts';
import { pickOption } from '../../../test/pickOption.ts';
import { StatusPagesPage } from '../StatusPagesPage.tsx';
import { StatusPagesCard } from '../StatusPagesCard.tsx';
import { IncidentPage } from './IncidentPage.tsx';

const org = (role: string) => ({ org: { id: 'o', name: 'Acme', slug: 'acme', role, created_at: '' } });
const page = (id: string, name: string) => ({
  id, slug: id, name, description: '', published: true, language: 'en', timezone: 'UTC', url: '', component_count: 1, created_at: '', updated_at: '',
});
const pages = { pages: [page('p1', 'Acme services'), page('p2', 'Beta')], address: { available: true, mode: 'path' } };
const comp = (id: string, pageId: string, name: string) => ({ id, page_id: pageId, display_name: name, description: '', position: 0, target: { kind: 'host', host_id: 'h1' } });
const incident = (over: Record<string, unknown> = {}) => ({
  id: 'i1', title: 'Website down', status: 'identified', impact: 'outage', created_at: '2026-12-01T10:00:00Z', updated_at: '2026-12-01T10:00:00Z',
  pages: [{ id: 'p1', name: 'Acme services' }], components: [{ id: 'c1', page_id: 'p1', name: 'Website' }],
  updates: [
    { id: 'u2', status: 'identified', body: 'Found **it**', body_html: '<p>Found <strong>it</strong></p>', created_at: '2026-12-01T10:30:00Z', first: false },
    { id: 'u1', status: 'investigating', body: 'Looking', body_html: '<p>Looking</p>', created_at: '2026-12-01T10:00:00Z', first: true },
  ],
  ...over,
});

const routes = [
  { path: '/status-pages', component: StatusPagesPage },
  { path: '/status-pages/incidents/$id', component: IncidentPage },
];

describe('Incidents tab', () => {
  it('lists incidents with impact and status, flags one on no page, and filters', async () => {
    const asked: string[] = [];
    mockApi({
      'GET /api/v1/orgs/acme': org('viewer'),
      'GET /api/v1/orgs/acme/status-pages': pages,
      'GET /api/v1/orgs/acme/incidents': (req: MockRequest) => (
        asked.push(req.search.toString()), { incidents: [incident({ updates: undefined }), incident({ id: 'i2', title: 'Old', status: 'resolved', impact: 'degraded', pages: [] })] }
      ),
    });
    renderRoutes(routes, '/o/acme/status-pages?tab=incidents');
    expect(await screen.findByRole('link', { name: 'Website down' })).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'Incidents' })).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByText('Outage')).toBeInTheDocument();
    expect(screen.getByText('Identified')).toBeInTheDocument();
    expect(screen.getByText('on 1 page')).toBeInTheDocument();
    expect(screen.getByText('On no page')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /New incident/ })).not.toBeInTheDocument();
    await pickOption(screen, 'Status', 'Open');
    await waitFor(() => expect(asked).toContain('status=open'));
    await pickOption(screen, 'Page', 'Beta');
    await waitFor(() => expect(asked).toContain('page_id=p2&status=open'));
  });

  it('opens an incident with a previewed first update on chosen pages and components', async () => {
    const user = userEvent.setup();
    let posted: unknown;
    let previewed: unknown;
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/status-pages': pages,
      'GET /api/v1/orgs/acme/incidents': { incidents: [] },
      'GET /api/v1/orgs/acme/status-pages/p1/components': { components: [comp('c1', 'p1', 'Website')] },
      'GET /api/v1/orgs/acme/status-pages/p2/components': { components: [comp('c2', 'p2', 'Shop')] },
      'POST /api/v1/orgs/acme/incidents/preview': (req: MockRequest) => ((previewed = req.body), { html: '<p>We <strong>know</strong></p>' }),
      'POST /api/v1/orgs/acme/incidents': (req: MockRequest) => ((posted = req.body), { incident: incident() }),
      'GET /api/v1/orgs/acme/incidents/i1': { incident: incident() },
    });
    renderRoutes(routes, '/o/acme/status-pages?tab=incidents');
    await user.click(await screen.findByRole('button', { name: /New incident/ }));
    const dialog = await screen.findByRole('dialog', { name: 'New incident' });
    await user.type(within(dialog).getByLabelText('Title'), 'Website down');
    await user.type(within(dialog).getByLabelText('First update'), 'We **know**');
    await user.click(within(dialog).getByRole('radio', { name: 'Preview' }));
    const preview = await within(dialog).findByRole('region', { name: 'Preview' });
    expect(await within(preview).findByText('know')).toBeInTheDocument();
    expect(previewed).toEqual({ body: 'We **know**' });
    await user.click(within(dialog).getByRole('checkbox', { name: 'Acme services' }));
    await user.click(within(dialog).getByRole('checkbox', { name: 'Beta' }));
    await user.click(await within(dialog).findByRole('checkbox', { name: 'Website' }));
    await user.click(await within(dialog).findByRole('checkbox', { name: 'Shop' }));
    // Unticking a page drops its components.
    await user.click(within(dialog).getByRole('checkbox', { name: 'Beta' }));
    expect(within(dialog).queryByRole('checkbox', { name: 'Shop' })).not.toBeInTheDocument();
    await user.click(within(dialog).getByRole('button', { name: 'Open incident' }));
    await waitFor(() =>
      expect(posted).toEqual({ title: 'Website down', impact: 'outage', status: 'investigating', body: 'We **know**', page_ids: ['p1'], component_ids: ['c1'] }),
    );
    expect(await screen.findByRole('heading', { name: 'Website down' })).toBeInTheDocument();
  });
});

describe('Incident page', () => {
  it('shows the updates as rendered, posts one, and deletes any but the first', async () => {
    const user = userEvent.setup();
    let posted: unknown;
    let deleted = '';
    let alertRead = false;
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/incidents/i1': { incident: incident({ alert_id: 'a1' }) },
      'POST /api/v1/orgs/acme/incidents/i1/updates': (req: MockRequest) => ((posted = req.body), { incident: incident() }),
      'DELETE /api/v1/orgs/acme/incidents/i1/updates/u2': (req: MockRequest) => ((deleted = req.path), { incident: incident() }),
      'GET /api/v1/orgs/acme/alerts/a1': () => ((alertRead = true), { alert: { id: 'a1', timeline: [] } }),
    });
    renderRoutes(routes, '/o/acme/status-pages/incidents/i1');
    expect(await screen.findByRole('heading', { name: 'Website down' })).toBeInTheDocument();
    const updates = screen.getByRole('region', { name: 'Updates' });
    expect(within(updates).getByText('it').tagName).toBe('STRONG');
    expect(screen.getByText('Started from an alert')).toBeInTheDocument();
    // The alert itself opens, not just the alerts list (fix round 1, finding 7).
    await user.click(screen.getByRole('button', { name: 'Show the alert' }));
    expect(await screen.findByRole('dialog', { name: 'Started from an alert' })).toBeInTheDocument();
    await waitFor(() => expect(alertRead).toBe(true));
    await user.keyboard('{Escape}');
    expect(screen.getByRole('link', { name: 'Acme services' })).toBeInTheDocument();
    // The first update has no Delete.
    expect(screen.getAllByRole('button', { name: 'Delete' })).toHaveLength(1);

    const form = screen.getByRole('form', { name: 'Post update' });
    await pickOption(within(form), 'Status', 'Resolved');
    await user.type(within(form).getByLabelText('Message'), 'Fixed.');
    await user.click(within(form).getByRole('button', { name: 'Post update' }));
    await waitFor(() => expect(posted).toEqual({ status: 'resolved', body: 'Fixed.' }));

    await user.click(screen.getByRole('button', { name: 'Delete' }));
    expect(await acceptConfirm(user)).toMatch(/Delete this update/);
    await waitFor(() => expect(deleted).toBe('/api/v1/orgs/acme/incidents/i1/updates/u2'));
  });

  it('hides writes from a viewer and the alert when the API leaves it out', async () => {
    mockApi({
      'GET /api/v1/orgs/acme': org('viewer'),
      'GET /api/v1/orgs/acme/incidents/i1': { incident: incident() },
    });
    renderRoutes(routes, '/o/acme/status-pages/incidents/i1');
    expect(await screen.findByRole('heading', { name: 'Website down' })).toBeInTheDocument();
    expect(screen.queryByText('Started from an alert')).not.toBeInTheDocument();
    expect(screen.queryByRole('form', { name: 'Post update' })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Delete' })).not.toBeInTheDocument();
  });
});

const failure = (status: number, detail: string) => new Response(JSON.stringify({ detail }), { status, headers: { 'Content-Type': 'application/json' } });

describe('Incident page: edits', () => {
  function operatorApi(extra: Record<string, unknown> = {}) {
    return {
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/incidents/i1': { incident: incident() },
      'GET /api/v1/orgs/acme/status-pages': pages,
      'GET /api/v1/orgs/acme/status-pages/p1/components': { components: [comp('c1', 'p1', 'Website')] },
      ...extra,
    };
  }

  it('says when the incident is on no page and affects no component, and marks an edited update', async () => {
    mockApi({
      ...operatorApi(),
      'GET /api/v1/orgs/acme/incidents/i1': {
        incident: incident({
          pages: [], components: [],
          updates: [{ id: 'u1', status: 'investigating', body: 'Looking', body_html: '<p>Looking</p>', created_at: '2026-12-01T10:00:00Z', edited_at: '2026-12-01T10:05:00Z', first: true }],
        }),
      },
    });
    renderRoutes(routes, '/o/acme/status-pages/incidents/i1');
    expect(await screen.findByRole('heading', { name: 'Website down' })).toBeInTheDocument();
    expect(screen.getByText(/it is shown nowhere until you publish it on a page again/)).toBeInTheDocument();
    expect(screen.getByText('None')).toBeInTheDocument();
    expect(screen.getByText('(edited)')).toBeInTheDocument();
  });

  it('corrects an update\'s text, and keeps the dialog open with the reason when that fails', async () => {
    const user = userEvent.setup();
    const bodies: unknown[] = [];
    let refuse = true;
    mockApi(operatorApi({
      'PUT /api/v1/orgs/acme/incidents/i1/updates/u2': (req: MockRequest) => (bodies.push(req.body), refuse ? failure(400, 'body too long') : { incident: incident() }),
    }));
    renderRoutes(routes, '/o/acme/status-pages/incidents/i1');
    const updates = await screen.findByRole('region', { name: 'Updates' });
    await user.click(within(updates).getAllByRole('button', { name: 'Edit' })[0]);
    const dialog = await screen.findByRole('dialog', { name: 'Edit update' });
    expect(within(dialog).getByText('For typo fixes: the update keeps its time and status.')).toBeInTheDocument();
    const message = within(dialog).getByLabelText('Message');
    expect(message).toHaveValue('Found **it**');
    await user.clear(message);
    await user.type(message, 'Found the cause');
    await user.click(within(dialog).getByRole('button', { name: 'Save' }));
    expect(await within(dialog).findByRole('alert')).toHaveTextContent('body too long');
    refuse = false;
    await user.click(within(dialog).getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Edit update' })).not.toBeInTheDocument());
    expect(bodies).toEqual([{ body: 'Found the cause' }, { body: 'Found the cause' }]);
  });

  it('closes the update editor on Cancel without saving', async () => {
    const user = userEvent.setup();
    mockApi(operatorApi());
    renderRoutes(routes, '/o/acme/status-pages/incidents/i1');
    const updates = await screen.findByRole('region', { name: 'Updates' });
    await user.click(within(updates).getAllByRole('button', { name: 'Edit' })[1]);
    const dialog = await screen.findByRole('dialog', { name: 'Edit update' });
    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Edit update' })).not.toBeInTheDocument());
  });

  it('shows why a posted update or a deleted one was refused', async () => {
    const user = userEvent.setup();
    mockApi(operatorApi({
      'POST /api/v1/orgs/acme/incidents/i1/updates': () => failure(409, 'incident was resolved meanwhile'),
      'DELETE /api/v1/orgs/acme/incidents/i1/updates/u2': () => failure(500, 'internal error'),
    }));
    renderRoutes(routes, '/o/acme/status-pages/incidents/i1');
    const form = await screen.findByRole('form', { name: 'Post update' });
    await user.type(within(form).getByLabelText('Message'), 'Still on it.');
    await user.click(within(form).getByRole('button', { name: 'Post update' }));
    expect(await within(form).findByRole('alert')).toHaveTextContent('incident was resolved meanwhile');
    expect(within(form).getByLabelText('Message')).toHaveValue('Still on it.');
    await user.click(screen.getByRole('button', { name: 'Delete' }));
    await acceptConfirm(user);
    expect(await screen.findByText('internal error')).toBeInTheDocument();
  });

  it('edits the incident\'s settings and says it saved', async () => {
    const user = userEvent.setup();
    let put: unknown;
    mockApi(operatorApi({
      'PUT /api/v1/orgs/acme/incidents/i1': (req: MockRequest) => ((put = req.body), { incident: incident({ title: 'Website slow' }) }),
    }));
    renderRoutes(routes, '/o/acme/status-pages/incidents/i1');
    await user.click(await screen.findByRole('button', { name: /Edit incident/ }));
    const dialog = await screen.findByRole('dialog', { name: 'Edit incident' });
    await user.clear(within(dialog).getByLabelText('Title'));
    await user.type(within(dialog).getByLabelText('Title'), 'Website slow');
    await user.click(within(dialog).getByRole('button', { name: 'Save' }));
    expect(await screen.findByText('Incident saved')).toBeInTheDocument();
    expect(put).toMatchObject({ title: 'Website slow' });
  });

  it('deletes the incident after confirming and returns to the incidents tab', async () => {
    const user = userEvent.setup();
    let deleted = false;
    mockApi(operatorApi({
      'DELETE /api/v1/orgs/acme/incidents/i1': () => ((deleted = true), {}),
      'GET /api/v1/orgs/acme/incidents': { incidents: [] },
    }));
    const router = renderRoutes(routes, '/o/acme/status-pages/incidents/i1');
    await user.click(await screen.findByRole('button', { name: /Delete incident/ }));
    expect(await acceptConfirm(user)).toBe('Delete the incident Website down with all its updates? It disappears from every status page.');
    await waitFor(() => expect(router.state.location.pathname).toBe('/o/acme/status-pages'));
    expect(router.state.location.search).toEqual({ tab: 'incidents' });
    expect(deleted).toBe(true);
    expect(await screen.findByText('Incident deleted')).toBeInTheDocument();
  });

  it('stays on the incident when the delete fails', async () => {
    const user = userEvent.setup();
    mockApi(operatorApi({
      'DELETE /api/v1/orgs/acme/incidents/i1': () => failure(500, 'internal error'),
    }));
    const router = renderRoutes(routes, '/o/acme/status-pages/incidents/i1');
    await user.click(await screen.findByRole('button', { name: /Delete incident/ }));
    await acceptConfirm(user);
    expect(await screen.findByText('internal error')).toBeInTheDocument();
    expect(router.state.location.pathname).toBe('/o/acme/status-pages/incidents/i1');
  });
});

describe('Create incident from a host', () => {
  it('prefills the components that show the host', async () => {
    const user = userEvent.setup();
    let asked = '';
    let posted: unknown;
    mockApi({
      'GET /api/v1/orgs/acme/status-components': { components: [] },
      'GET /api/v1/orgs/acme/incidents/suggest': (req: MockRequest) => ((asked = req.search.toString()), { page_ids: ['p1'], component_ids: ['c1'] }),
      'GET /api/v1/orgs/acme/status-pages': pages,
      'GET /api/v1/orgs/acme/status-pages/p1/components': { components: [comp('c1', 'p1', 'Website'), comp('c3', 'p1', 'Mail')] },
      'POST /api/v1/orgs/acme/incidents': (req: MockRequest) => ((posted = req.body), { incident: incident() }),
      'GET /api/v1/orgs/acme': org('operator'),
      'GET /api/v1/orgs/acme/incidents/i1': { incident: incident() },
    });
    renderRoutes(
      [
        { path: '/hosts/$id', component: () => <StatusPagesCard org="acme" target={{ kind: 'host', hostId: 'h1' }} canWrite /> },
        { path: '/status-pages/incidents/$id', component: IncidentPage },
      ],
      '/o/acme/hosts/h1',
    );
    const card = await screen.findByRole('region', { name: 'Status pages' });
    await user.click(within(card).getByRole('button', { name: /Create incident/ }));
    const dialog = await screen.findByRole('dialog', { name: 'New incident' });
    expect(asked).toBe('host_id=h1');
    expect(within(dialog).getByLabelText('Title')).toHaveValue('');
    expect(within(dialog).getByRole('checkbox', { name: 'Acme services' })).toBeChecked();
    expect(await within(dialog).findByRole('checkbox', { name: 'Website' })).toBeChecked();
    expect(within(dialog).getByRole('checkbox', { name: 'Mail' })).not.toBeChecked();
    await user.type(within(dialog).getByLabelText('Title'), 'Website down');
    await user.type(within(dialog).getByLabelText('First update'), 'Looking');
    await user.click(within(dialog).getByRole('button', { name: 'Open incident' }));
    await waitFor(() => expect(posted).toMatchObject({ page_ids: ['p1'], component_ids: ['c1'] }));
    expect(await screen.findByRole('heading', { name: 'Website down' })).toBeInTheDocument();
  });
});
