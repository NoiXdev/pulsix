import { describe, expect, it } from 'vitest';
import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient } from '@tanstack/react-query';
import { mockApi } from '../../test/mockApi.ts';
import { renderRoutes } from '../../test/renderRoutes.tsx';
import type { AssistantTool, AssistantToolCatalogue } from '../../api/types.ts';
import { DeveloperPage } from './DeveloperPage.tsx';
import { validateDeveloperSearch } from './developerTabs.ts';

const org = (role: string) => ({ org: { id: 'o', name: 'Acme', slug: 'acme', role, created_at: '' } });

const tool = (over: Partial<AssistantTool>): AssistantTool => ({
  name: 'list_hosts',
  title: 'List hosts',
  description: 'Hosts of the organization.',
  read_only: true,
  destructive: false,
  area: 'inventory.read',
  permissions: ['hosts.read', 'inventory.read'],
  minimum_role: 'viewer',
  extra_permissions: [],
  personal_only: false,
  available: true,
  inputs: [],
  ...over,
});

const catalogue = (over: Partial<AssistantToolCatalogue> = {}): AssistantToolCatalogue => ({
  assistant_enabled: false,
  role: 'viewer',
  endpoint_path: '/api/mcp',
  personal_endpoint_path: '/api/mcp/o/acme',
  tools: [
    tool({ inputs: [{ name: 'zone_id', type: 'string', description: 'only hosts in this zone', required: false }] }),
    tool({ name: 'update_host', title: 'Update host', read_only: false, area: 'inventory.write', minimum_role: 'operator', available: false }),
    tool({
      name: 'reject_device', title: 'Reject device', read_only: false, destructive: true, area: 'devices.approve',
      minimum_role: 'operator', extra_permissions: ['devices.approve'], personal_only: true, available: false,
    }),
  ],
  ...over,
});

function render(path: string, role = 'viewer', body = catalogue(), locale?: 'de') {
  mockApi({ 'GET /api/v1/orgs/acme': org(role), 'GET /api/v1/orgs/acme/assistant/tools': body });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return renderRoutes([{ path: '/developer', component: DeveloperPage }], path, qc, locale);
}

describe('DeveloperPage', () => {
  it('links the API explorer in a new tab instead of framing it', async () => {
    render('/o/acme/developer');
    const open = await screen.findByRole('link', { name: /Open the API explorer/ });
    expect(open).toHaveAttribute('href', '/api/explorer');
    expect(open).toHaveAttribute('target', '_blank');
    expect(document.querySelector('iframe')).toBeNull();
    expect(screen.getByRole('tab', { name: 'API' })).toHaveAttribute('aria-selected', 'true');
  });

  it('links the organization tokens only for a role that manages them', async () => {
    render('/o/acme/developer');
    expect(await screen.findByText(/which an admin creates under Settings/)).toBeInTheDocument();
    expect(screen.queryByRole('link', { name: /an organization token under Settings/ })).toBeNull();
  });

  it('links the organization tokens for an admin', async () => {
    render('/o/acme/developer', 'admin');
    expect(await screen.findByRole('link', { name: /an organization token under Settings/ })).toHaveAttribute('href', '/o/acme/settings/tokens');
  });

  it('opens the MCP tab from the strip', async () => {
    const router = render('/o/acme/developer');
    await userEvent.click(await screen.findByRole('tab', { name: 'MCP' }));
    expect(validateDeveloperSearch(router.state.location.search as Record<string, unknown>)).toEqual({ tab: 'mcp' });
    expect(await screen.findByText('3 tools')).toBeInTheDocument();
  });

  it('lists every tool, marking the ones the role cannot use instead of hiding them', async () => {
    render('/o/acme/developer?tab=mcp');
    expect(await screen.findByText('Assistant access off')).toBeInTheDocument();
    expect(screen.getByText(/No assistant can connect until an admin/)).toBeInTheDocument();
    expect(screen.queryByRole('link', { name: 'Settings → General' })).toBeNull();
    expect(screen.getByText(/shown in English/)).toBeInTheDocument();
    expect(screen.getByText(window.location.origin + '/api/mcp')).toBeInTheDocument();
    expect(screen.getByText(window.location.origin + '/api/mcp/o/acme')).toBeInTheDocument();
    // Fix round 1 (M5): personal assistant tokens are made on the personal
    // tokens page (My account → API tokens), which offers the assistant kind.
    expect(screen.getByRole('link', { name: /your own under My account → API tokens/ })).toHaveAttribute('href', '/account/tokens');

    const hosts = screen.getByRole('article', { name: 'list_hosts' });
    expect(hosts).toHaveAttribute('data-available', 'true');
    expect(within(hosts).getByText('Reads')).toBeInTheDocument();
    expect(within(hosts).queryByText(/^Needs/)).toBeNull();
    expect(within(hosts).getByText('Hosts of the organization.')).toHaveAttribute('lang', 'en');
    expect(within(hosts).getByText('only hosts in this zone')).toBeInTheDocument();

    const update = screen.getByRole('article', { name: 'update_host' });
    expect(update).toHaveAttribute('data-available', 'false');
    // Fix round 1 (M4): the pill carries the state; nothing is faded below
    // readable contrast, only the name takes the muted text colour.
    expect(update.className).not.toMatch(/opacity/);
    expect(within(update).getByText('update_host')).toHaveClass('text-muted-foreground');
    expect(within(hosts).getByText('list_hosts')).not.toHaveClass('text-muted-foreground');
    expect(within(update).getByText('Needs Operator')).toBeInTheDocument();
    expect(within(update).getByText('Changes')).toBeInTheDocument();

    const reject = screen.getByRole('article', { name: 'reject_device' });
    expect(within(reject).getByText('Cannot be undone')).toBeInTheDocument();
    expect(within(reject).getByText('Personal token only')).toBeInTheDocument();
    expect(within(reject).getByText('Needs Operator or the extra permission devices.approve')).toBeInTheDocument();

    // Grouped under the area that unlocks them, with its localized label.
    expect(screen.getByRole('heading', { name: /Inventory: write/ })).toBeInTheDocument();
  });

  it('says when assistant access is on', async () => {
    render('/o/acme/developer?tab=mcp', 'viewer', catalogue({ assistant_enabled: true }));
    expect(await screen.findByText('Assistant access on')).toBeInTheDocument();
  });

  it('links an admin to the switch while assistant access is off', async () => {
    render('/o/acme/developer?tab=mcp', 'admin');
    expect(await screen.findByRole('link', { name: 'Settings → General' })).toHaveAttribute('href', '/o/acme/settings/general');
  });

  it('speaks German around tool texts that stay English', async () => {
    render('/o/acme/developer?tab=mcp', 'viewer', catalogue(), 'de');
    expect(await screen.findByText('3 Werkzeuge')).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'MCP' })).toBeInTheDocument();
    expect(screen.getByText(/stehen auf Englisch/)).toBeInTheDocument();
    const update = screen.getByRole('article', { name: 'update_host' });
    expect(within(update).getByText('Braucht Operator')).toBeInTheDocument();
    expect(within(update).getByText('Hosts of the organization.')).toHaveAttribute('lang', 'en');
  });
});
