import { describe, expect, it } from 'vitest';
import userEvent from '@testing-library/user-event';
import { screen, waitFor } from '@testing-library/react';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { renderRoutes } from '../../test/renderRoutes.tsx';
import { HostVirtualizationSection } from './HostVirtualizationSection.tsx';
import { ct, web } from '../clusters/clusterFixtures.ts';

const URL = 'GET /api/v1/orgs/acme/hosts/h1/virtualization';
const none = { node: null, guest: null, ambiguous: false, proxmox_detected: false };

function renderSection(canWrite = true) {
  renderRoutes(
    [{ path: '/hosts/$id', component: () => <HostVirtualizationSection org="acme" hostId="h1" canRead canWrite={canWrite} /> }],
    '/o/acme/hosts/h1',
  );
}

describe('HostVirtualizationSection', () => {
  it('shows the node, its cluster and its guests as rows', async () => {
    mockApi({
      [URL]: { ...none, node: { cluster_id: 'c1', cluster_name: 'lab', kind: 'proxmox', name: 'pve1', state: { version: '8.2.4', quorate: true, updates_pending: 0, replication: [] }, reported_at: '', guests: [web, ct] } },
    });
    renderSection();
    expect(await screen.findByRole('link', { name: 'lab' })).toHaveAttribute('href', '/o/acme/clusters/c1');
    expect(screen.getByText('web01')).toBeInTheDocument();
    expect(screen.getByText('db')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'web01.acme' })).toBeInTheDocument();
  });

  it('says where a linked guest runs', async () => {
    mockApi({
      [URL]: { ...none, guest: { cluster_id: 'c1', cluster_name: 'lab', kind: 'proxmox', node_name: 'pve2', node_host_id: 'h2', guest_id: '101', type: 'qemu', name: 'web01' } },
    });
    renderSection();
    expect(await screen.findByText(/Runs on node/)).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'pve2' })).toHaveAttribute('href', '/o/acme/hosts/h2');
    expect(screen.getByRole('link', { name: 'lab' })).toHaveAttribute('href', '/o/acme/clusters/c1');
  });

  it('says when several guests match the host', async () => {
    mockApi({ [URL]: { ...none, ambiguous: true } });
    renderSection();
    expect(await screen.findByText(/Several guests/)).toBeInTheDocument();
  });

  it('offers to turn Proxmox monitoring on and adds a host-bound check', async () => {
    const posted: unknown[] = [];
    let detected = true;
    mockApi({
      [URL]: () => ({ ...none, proxmox_detected: detected }),
      'POST /api/v1/orgs/acme/checks': (req: MockRequest) => {
        posted.push(req.body);
        detected = false;
        return { check: { id: 'k1' } };
      },
    });
    renderSection();
    await userEvent.click(await screen.findByRole('button', { name: 'Turn on' }));
    await waitFor(() => expect(posted).toEqual([{ key: 'proxmox', plugin: 'proxmox', interval_seconds: 60, binding_kind: 'host', host_id: 'h1' }]));
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Turn on' })).not.toBeInTheDocument());
  });

  it('does not offer it without checks.write, and renders nothing for an ordinary host', async () => {
    mockApi({ [URL]: { ...none, proxmox_detected: true } });
    renderSection(false);
    await waitFor(() => expect(screen.queryByText('Proxmox VE detected')).not.toBeInTheDocument());
    expect(screen.queryByRole('heading', { name: 'Proxmox VE' })).not.toBeInTheDocument();
  });
});
