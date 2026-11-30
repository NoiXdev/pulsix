import { describe, expect, it } from 'vitest';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, Outlet, RouterProvider } from '@tanstack/react-router';
import { ToastProvider } from '../../../ui/toast.tsx';
import { I18nProvider } from '../../../i18n/I18nProvider.tsx';
import { mockApi, type MockRequest } from '../../../test/mockApi.ts';
import { pickOption } from '../../../test/pickOption.ts';
import { pressStart } from '../../../test/runStart.ts';
import type { Template } from '../../../api/types.ts';
import { RunTemplateConfirmDialog } from './RunTemplateConfirmDialog.tsx';

const base = { playbook_id: 'pb1', scope: {}, limit: '', extra_vars: {}, revision: 1, created_at: '', updated_at: '' };
const tpl = (id: string, name: string, over: Record<string, unknown> = {}) => ({ id, name, ...base, follow_ups: [], ...over }) as unknown as Template;

const A = tpl('a', 'alpha', { follow_ups: [{ template_id: 'b', template_name: 'beta', position: 0 }] });
const PLAIN = tpl('p', 'plain');

function renderDialog(template: Template, onClose = () => undefined, locale: 'en' | 'de' = 'en') {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const rootRoute = createRootRoute();
  const orgRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/o/$org',
    component: () => (
      <>
        <RunTemplateConfirmDialog org="acme" template={template} onClose={onClose} />
        <Outlet />
      </>
    ),
  });
  const runRoute = createRoute({ getParentRoute: () => orgRoute, path: '/runs/$id', component: () => <div>RUN VIEW</div> });
  const router = createRouter({
    routeTree: rootRoute.addChildren([orgRoute.addChildren([runRoute])]),
    history: createMemoryHistory({ initialEntries: ['/o/acme'] }),
  });
  render(
    <I18nProvider locale={locale}>
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <RouterProvider router={router} />
        </ToastProvider>
      </QueryClientProvider>
    </I18nProvider>,
  );
  return router;
}

function setup(id = 'a', preview?: unknown) {
  const posts: MockRequest[] = [];
  mockApi({
    'GET /api/v1/orgs/acme/job-templates': { templates: [A, PLAIN, tpl('b', 'beta'), tpl('c', 'gamma')] },
    ...(preview ? { [`GET /api/v1/orgs/acme/job-templates/${id}/enrollment-preview`]: preview } : {}),
    [`POST /api/v1/orgs/acme/job-templates/${id}/run`]: (req: MockRequest) => {
      posts.push(req);
      return new Response(JSON.stringify({ jobs: [{ id: 'job-1' }] }), { status: 202, headers: { 'Content-Type': 'application/json' } });
    },
    [`POST /api/v1/orgs/acme/job-templates/${id}/dry-run`]: (req: MockRequest) => {
      posts.push(req);
      return new Response(JSON.stringify({ jobs: [{ id: 'job-1' }] }), { status: 202, headers: { 'Content-Type': 'application/json' } });
    },
  });
  return posts;
}


describe('RunTemplateConfirmDialog', () => {
  it('asks "Start <template>?" with Cancel focused, and Cancel sends nothing', async () => {
    const user = userEvent.setup();
    const posts = setup('p');
    let closed = false;
    renderDialog(PLAIN, () => {
      closed = true;
    });
    const dialog = await screen.findByRole('dialog', { name: 'Start plain?' });
    const cancel = within(dialog).getByRole('button', { name: 'Cancel' });
    expect(cancel).toHaveFocus();
    expect(within(dialog).getByText('plain', { selector: 'dd *' })).toBeInTheDocument();
    // Enter on the focused Cancel closes; nothing starts.
    await user.keyboard('{Enter}');
    expect(closed).toBe(true);
    expect(posts).toHaveLength(0);
  });

  it('starts the run for real with no body and opens it', async () => {
    const posts = setup('p');
    const router = renderDialog(PLAIN);
    const dialog = await screen.findByRole('dialog', { name: 'Start plain?' });
    expect(within(dialog).queryByLabelText('Follow-ups on success')).toBeNull();
    await pressStart(dialog);
    expect(await screen.findByText('RUN VIEW')).toBeInTheDocument();
    expect(posts).toHaveLength(1);
    expect(posts[0].body).toBeUndefined();
    expect(router.state.location.pathname).toBe('/o/acme/runs/job-1');
    expect(await screen.findByText('Run of plain started')).toBeInTheDocument();
  });

  it('starts a dry run on the dry-run route with no body, never the follow-ups', async () => {
    const user = userEvent.setup();
    const posts = setup();
    renderDialog(A);
    const dialog = await screen.findByRole('dialog', { name: 'Start alpha?' });
    await within(dialog).findByText('beta');
    expect(within(dialog).getByText('A dry run starts no follow-ups.')).toBeInTheDocument();
    await user.click(within(dialog).getByRole('button', { name: 'Start as dry run' }));
    expect(await screen.findByText('RUN VIEW')).toBeInTheDocument();
    expect(posts.map((p) => [p.path, p.body])).toEqual([['/api/v1/orgs/acme/job-templates/a/dry-run', undefined]]);
    expect(await screen.findByText('Dry run of alpha started')).toBeInTheDocument();
  });

  it('preselects the follow-ups and sends the whole list when one is added', async () => {
    const posts = setup();
    renderDialog(A);
    const dialog = await screen.findByRole('dialog', { name: 'Start alpha?' });
    const list = await within(dialog).findByRole('list', { name: 'Chosen follow-ups' });
    expect(within(list).getAllByRole('listitem').map((li) => li.textContent)).toEqual(['beta']);
    await pickOption(within(dialog), 'Follow-ups on success', 'gamma');
    await pressStart(dialog);
    await waitFor(() => expect(posts).toHaveLength(1));
    expect(posts[0].body).toEqual({ follow_ups: ['b', 'c'] });
  });

  it('sends an empty list when every follow-up is deselected', async () => {
    const user = userEvent.setup();
    const posts = setup();
    renderDialog(A);
    const dialog = await screen.findByRole('dialog', { name: 'Start alpha?' });
    await user.click(await within(dialog).findByRole('button', { name: 'Remove beta' }));
    await pressStart(dialog);
    await waitFor(() => expect(posts).toHaveLength(1));
    expect(posts[0].body).toEqual({ follow_ups: [] });
  });

  it('names the hosts the run enrols the agent on and sends them', async () => {
    const posts = setup('p', { enrols: true, hosts: [{ id: 'h1', name: 'web-01' }, { id: 'h2', name: 'web-02' }] });
    renderDialog(PLAIN);
    const dialog = await screen.findByRole('dialog', { name: 'Start plain?' });
    expect(await within(dialog).findByText('web-01, web-02')).toBeInTheDocument();
    expect(within(dialog).getByText('A dry run enrols no agent.')).toBeInTheDocument();
    await pressStart(dialog);
    await waitFor(() => expect(posts).toHaveLength(1));
    expect(posts[0].body).toEqual({ enroll_host_ids: ['h1', 'h2'] });
  });

  it('starts one run however often Start run is pressed while the route changes', async () => {
    const user = userEvent.setup();
    const posts = setup('p');
    renderDialog(PLAIN);
    const dialog = await screen.findByRole('dialog', { name: 'Start plain?' });
    const run = within(dialog).getByRole('button', { name: 'Start run' });
    await waitFor(() => expect(run).toBeEnabled());
    await user.click(run);
    await user.click(run);
    await user.click(within(dialog).getByRole('button', { name: 'Start as dry run' }));
    await screen.findByText('RUN VIEW');
    expect(posts).toHaveLength(1);
  });

  it('speaks German', async () => {
    setup();
    renderDialog(A, undefined, 'de');
    const dialog = await screen.findByRole('dialog', { name: 'alpha starten?' });
    expect(within(dialog).getByRole('button', { name: 'Abbrechen' })).toHaveFocus();
    expect(within(dialog).getByRole('button', { name: 'Als Probelauf starten' })).toBeInTheDocument();
    expect(within(dialog).getByRole('button', { name: 'Lauf starten' })).toBeInTheDocument();
    expect(within(dialog).getByText('Ein Probelauf startet keine Folgeläufe.')).toBeInTheDocument();
  });
});
