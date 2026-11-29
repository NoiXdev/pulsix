import { describe, expect, it } from 'vitest';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient } from '@tanstack/react-query';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { ADMIN, renderRoutes } from '../../test/renderRoutes.tsx';
import { chooseRowAction, openRowMenu } from '../../test/wholeList.ts';
import { meQueryKey } from '../../api/hooks/useMe.ts';
import { ReposPage } from './ReposPage.tsx';

const ORG = { org: { id: 'org-1', name: 'Acme', slug: 'acme', role: 'owner', created_at: '' } };
const repo = (over: Record<string, unknown> = {}) => ({
  id: 'r1', name: 'infra', url: 'https://git.example/acme/infra.git', branch: 'main', subpath: '',
  created_at: '', updated_at: '', ...over,
});
const preview = (over: Record<string, unknown> = {}) => ({
  preview: {
    name: 'infra', url: 'https://git.example/acme/infra.git', branch: 'main', subpath: '',
    projections: 2, name_taken_by: [], same_url: [], ...over,
  },
});

function renderPage(me: unknown) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryData(meQueryKey, me);
  return renderRoutes([{ path: '/repos', component: ReposPage }], '/o/acme/repos', qc);
}

function baseRoutes(over: Record<string, unknown> = {}) {
  return {
    'GET /api/v1/orgs/acme': ORG,
    'GET /api/v1/orgs/acme/repos': { repos: [repo(), repo({ id: 'r2', name: 'base', shared_repo_id: 'd9' })] },
    'GET /api/v1/orgs/acme/credentials': { credentials: [] },
    ...over,
  };
}

describe('Make shared', () => {
  it('is offered to an instance admin on an own repository only', async () => {
    const user = userEvent.setup();
    mockApi(baseRoutes());
    renderPage(ADMIN);
    await openRowMenu(user, 'infra');
    expect(await screen.findByRole('menuitem', { name: 'Make shared…' })).toBeInTheDocument();
    await user.keyboard('{Escape}');
    await openRowMenu(user, 'base');
    expect(screen.queryByRole('menuitem', { name: 'Make shared…' })).not.toBeInTheDocument();
  });

  it('is not offered to someone who is not an instance admin', async () => {
    const user = userEvent.setup();
    mockApi(baseRoutes());
    renderPage({ ...ADMIN, instance_admin: false });
    await openRowMenu(user, 'infra');
    expect(screen.queryByRole('menuitem', { name: 'Make shared…' })).not.toBeInTheDocument();
  });

  it('lists the effects and same-address organizations, then makes it shared', async () => {
    const user = userEvent.setup();
    const posted: unknown[] = [];
    mockApi(
      baseRoutes({
        'GET /api/v1/admin/repos/definitions/share-preview': (req: MockRequest) => {
          expect(req.search.get('org_id')).toBe('org-1');
          expect(req.search.get('repo_id')).toBe('r1');
          return preview({ same_url: [{ id: 'o2', slug: 'beta', name: 'Beta' }] });
        },
        'POST /api/v1/admin/repos/definitions/share': (req: MockRequest) => {
          posted.push(req.body);
          return { definition: { id: 'd1', name: 'infra', url: '', branch: 'main', subpath: '', origin_org_id: 'org-1' } };
        },
      }),
    );
    renderPage(ADMIN);
    await chooseRowAction(user, 'infra', 'Make shared…');
    const dialog = await screen.findByRole('dialog', { name: 'Make infra shared' });
    expect(await within(dialog).findByText('2 other organizations get it, without a credential: each adds its own.')).toBeInTheDocument();
    expect(within(dialog).getByText(/same address/)).toBeInTheDocument();
    expect(within(dialog).getByText("The repository's address, branch and subpath become visible to every organization. Its credential does not.")).toBeInTheDocument();
    expect(within(dialog).getByText('Beta')).toBeInTheDocument();
    await user.click(within(dialog).getByRole('button', { name: 'Make shared' }));
    await waitFor(() => expect(posted).toEqual([{ org_id: 'org-1', repo_id: 'r1' }]));
    expect(await screen.findByText('infra is now shared with every organization')).toBeInTheDocument();
  });

  it('cannot be confirmed while another organization has the name', async () => {
    const user = userEvent.setup();
    mockApi(baseRoutes({
      'GET /api/v1/admin/repos/definitions/share-preview': preview({ name_taken_by: [{ id: 'o3', slug: 'gamma', name: 'Gamma' }] }),
    }));
    renderPage(ADMIN);
    await chooseRowAction(user, 'infra', 'Make shared…');
    const dialog = await screen.findByRole('dialog', { name: 'Make infra shared' });
    expect(await within(dialog).findByText('Gamma')).toBeInTheDocument();
    expect(within(dialog).getByRole('button', { name: 'Make shared' })).toBeDisabled();
  });

  it('shows a refusal from the preview', async () => {
    const user = userEvent.setup();
    mockApi(baseRoutes({
      'GET /api/v1/admin/repos/definitions/share-preview': () =>
        new Response(JSON.stringify({ detail: 'invalid url: must not embed a password or access token' }), {
          status: 400, headers: { 'Content-Type': 'application/json' },
        }),
    }));
    renderPage(ADMIN);
    await chooseRowAction(user, 'infra', 'Make shared…');
    const dialog = await screen.findByRole('dialog', { name: 'Make infra shared' });
    expect(await within(dialog).findByText(/must not embed a password/)).toBeInTheDocument();
    expect(within(dialog).getByRole('button', { name: 'Make shared' })).toBeDisabled();
  });
});
