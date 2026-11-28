import { describe, expect, it } from 'vitest';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { mockApi, type MockRequest } from '../../../test/mockApi.ts';
import { ADMIN, renderRoutes } from '../../../test/renderRoutes.tsx';
import { pickOption } from '../../../test/pickOption.ts';
import { SharedReposPage } from './SharedReposPage.tsx';

const def = (over: Record<string, unknown> = {}) => ({
  id: 'd1', name: 'infra', url: 'https://git.example/acme/infra.git', branch: 'main', subpath: '', ...over,
});
const org = (id: string, name: string, over: Record<string, unknown> = {}) => ({
  org: { id, slug: name.toLowerCase(), name }, repo_id: `r-${id}`, origin: false, configured: false, uses: [], ...over,
});

function renderPage() {
  return renderRoutes([{ path: '/settings/shared/repos', component: SharedReposPage }], '/o/acme/settings/shared/repos');
}

function routes(preview: unknown, over: Record<string, unknown> = {}) {
  return {
    'GET /api/v1/auth/me': ADMIN,
    'GET /api/v1/admin/repos/definitions': { definitions: [def({ origin_org_id: 'o1' })] },
    'GET /api/v1/admin/repos/definitions/d1/unshare-preview': { preview },
    ...over,
  };
}

async function openDialog(user: ReturnType<typeof userEvent.setup>) {
  await user.click(await screen.findByRole('button', { name: 'Actions for infra' }));
  await user.click(screen.getByRole('menuitem', { name: 'Make organization-only…' }));
  return screen.findByRole('dialog', { name: 'Make infra organization-only' });
}

describe('Make organization-only', () => {
  it('preselects the origin, lists configured organizations and gives it back', async () => {
    const user = userEvent.setup();
    const posted: unknown[] = [];
    mockApi(
      routes(
        {
          definition: def({ origin_org_id: 'o1' }), templates: [],
          organizations: [
            org('o1', 'Acme', { origin: true, uses: ['job_template', 'schedule'] }),
            org('o2', 'Beta', { configured: true }),
            org('o3', 'Gamma'),
          ],
        },
        {
          'POST /api/v1/admin/repos/definitions/d1/unshare': (req: MockRequest) => {
            posted.push(req.body);
            return { org_id: 'o1', repo_id: 'r-o1' };
          },
        },
      ),
    );
    renderPage();
    const dialog = await openDialog(user);
    expect(await within(dialog).findByText('2 other organizations lose it.')).toBeInTheDocument();
    expect(within(dialog).getByText(/had set a credential/)).toBeInTheDocument();
    expect(within(dialog).getByText('Beta')).toBeInTheDocument();
    await user.click(within(dialog).getByRole('button', { name: 'Make organization-only' }));
    await waitFor(() => expect(posted).toEqual([{ org_id: 'o1' }]));
    expect(await screen.findByText('infra now belongs to Acme only')).toBeInTheDocument();
  });

  it('names the organizations that still use it and cannot be confirmed', async () => {
    const user = userEvent.setup();
    mockApi(routes({
      definition: def({ origin_org_id: 'o1' }), templates: [],
      organizations: [org('o1', 'Acme', { origin: true }), org('o2', 'Beta', { uses: ['job_trigger', 'run'] })],
    }));
    renderPage();
    const dialog = await openDialog(user);
    expect(await within(dialog).findByText('Beta (triggers, runs)')).toBeInTheDocument();
    expect(within(dialog).getByRole('button', { name: 'Make organization-only' })).toBeDisabled();
  });

  it('asks for an organization when the origin is unknown, and judges the pick', async () => {
    const user = userEvent.setup();
    mockApi(routes({
      definition: def(), templates: [],
      organizations: [org('o1', 'Acme'), org('o2', 'Beta', { uses: ['playbook'] })],
    }));
    renderPage();
    const dialog = await openDialog(user);
    await within(dialog).findByText(/chosen organization keeps/);
    expect(within(dialog).getByRole('button', { name: 'Make organization-only' })).toBeDisabled();
    await pickOption(within(dialog), 'Organization that keeps it', 'Acme');
    expect(await within(dialog).findByText('Beta (a playbook)')).toBeInTheDocument();
    expect(within(dialog).getByRole('button', { name: 'Make organization-only' })).toBeDisabled();
    await pickOption(within(dialog), 'Organization that keeps it', 'Beta');
    await waitFor(() => expect(within(dialog).queryByText(/Still used by/)).not.toBeInTheDocument());
    expect(within(dialog).getByRole('button', { name: 'Make organization-only' })).toBeEnabled();
  });

  it('is blocked by a job template definition on it', async () => {
    const user = userEvent.setup();
    mockApi(routes({
      definition: def({ origin_org_id: 'o1' }), templates: ['site'],
      organizations: [org('o1', 'Acme', { origin: true })],
    }));
    renderPage();
    const dialog = await openDialog(user);
    expect(await within(dialog).findByText('site')).toBeInTheDocument();
    expect(within(dialog).getByRole('button', { name: 'Make organization-only' })).toBeDisabled();
  });
});
