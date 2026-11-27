import { describe, expect, it } from 'vitest';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { mockApi } from '../../test/mockApi.ts';
import { renderRoutes } from '../../test/renderRoutes.tsx';
import { ClustersPage } from './ClustersPage.tsx';
import { ClusterPage } from './ClusterPage.tsx';
import { labView, lab, org, solo } from './clusterFixtures.ts';

describe('ClustersPage', () => {
  it('lists the clusters with members, guests and quorum', async () => {
    mockApi({
      'GET /api/v1/orgs/acme': org('viewer'),
      'GET /api/v1/orgs/acme/clusters': { clusters: [solo, lab] },
    });
    renderRoutes([{ path: '/clusters', component: ClustersPage }], '/o/acme/clusters');
    expect(await screen.findByRole('link', { name: 'lab' })).toHaveAttribute('href', '/o/acme/clusters/c1');
    expect(screen.getByText('2 of 3 online')).toBeInTheDocument();
    expect(screen.getByText('2 of 3 running')).toBeInTheDocument();
    expect(screen.getByText('Quorate')).toBeInTheDocument();
    expect(screen.getByText('Standalone node')).toBeInTheDocument();
  });

  it('says how to get a cluster when there is none', async () => {
    mockApi({ 'GET /api/v1/orgs/acme': org('viewer'), 'GET /api/v1/orgs/acme/clusters': { clusters: [] } });
    renderRoutes([{ path: '/clusters', component: ClustersPage }], '/o/acme/clusters');
    expect(await screen.findByText(/No clusters yet/)).toBeInTheDocument();
  });

  it('shows a cluster kept without nodes as such (backlog 3.133a)', async () => {
    mockApi({ 'GET /api/v1/orgs/acme': org('viewer'), 'GET /api/v1/orgs/acme/clusters': { clusters: [{ ...lab, nodes: 0 }] } });
    renderRoutes([{ path: '/clusters', component: ClustersPage }], '/o/acme/clusters');
    expect(await screen.findByText('No nodes reporting')).toBeInTheDocument();
  });

  it('shows a cluster without quorum', async () => {
    mockApi({ 'GET /api/v1/orgs/acme': org('viewer'), 'GET /api/v1/orgs/acme/clusters': { clusters: [{ ...lab, quorate: false }] } });
    renderRoutes([{ path: '/clusters', component: ClustersPage }], '/o/acme/clusters');
    expect(await screen.findByText('No quorum')).toBeInTheDocument();
  });
});

describe('ClusterPage', () => {
  it('shows nodes, guests with their node and own host, storages and the Proxmox state', async () => {
    mockApi({ 'GET /api/v1/orgs/acme': org('viewer'), 'GET /api/v1/orgs/acme/clusters/c1': labView });
    renderRoutes([{ path: '/clusters/$id', component: ClusterPage }], '/o/acme/clusters/c1');
    expect(await screen.findByRole('heading', { name: 'lab' })).toBeInTheDocument();
    // Nodes: a member without a host, an offline one.
    expect(screen.getByRole('link', { name: 'pve1.acme' })).toHaveAttribute('href', '/o/acme/hosts/h1');
    expect(screen.getByText('No Pulsix host')).toBeInTheDocument();
    expect(screen.getAllByText('Offline').length).toBe(1);
    // Guests: the linked own host, an ambiguous one, one that should run and does not.
    expect(screen.getByRole('link', { name: 'web01.acme' })).toHaveAttribute('href', '/o/acme/hosts/h9');
    expect(screen.getByText('Ambiguous')).toHaveAttribute('title', expect.stringContaining('Several hosts'));
    expect(screen.getByText('Should run')).toBeInTheDocument();
    // CPU against its cores, memory against its limit (fix round 1, M10).
    expect(screen.getByText('13% of 4 cores')).toBeInTheDocument();
    expect(screen.getByText('2 cores')).toBeInTheDocument();
    expect(screen.getByText('2 GiB / 8 GiB')).toBeInTheDocument();
    expect(screen.getAllByText('No backup').length).toBe(2);
    // Storages and the Proxmox panel.
    expect(screen.getByText('Not active')).toBeInTheDocument();
    expect(screen.getByText('2 managed, 1 in error')).toBeInTheDocument();
    expect(screen.getByText('HEALTH_WARN')).toBeInTheDocument();
    expect(screen.getByText('101-0 → pve2')).toBeInTheDocument();
    expect(screen.getByText(/failed 3 times/)).toBeInTheDocument();
  });

  it("lists the cluster's open alerts, a cluster alert named by its cluster (backlog 3.133a)", async () => {
    let asked: URLSearchParams | undefined;
    mockApi({
      'GET /api/v1/orgs/acme': org('viewer'),
      'GET /api/v1/orgs/acme/clusters/c1': labView,
      'GET /api/v1/orgs/acme/alerts': (req: { search: URLSearchParams }) => {
        asked = req.search;
        return {
          alerts: [
            {
              id: 'a1', host_id: '', host_name: '', cluster_id: 'c1', cluster_name: 'lab', scope: 'tuple',
              check_key: 'proxmox', item: 'cluster', metric: 'pve.quorate', opened_at: '2026-11-27T10:00:00Z',
              severity: 'crit', peak_severity: 'crit', snooze_until_change: false, was_flapping: false, muted: false,
              detail: 'pve1: crit (0) · pve2: ok (1)',
            },
          ],
        };
      },
    });
    renderRoutes([{ path: '/clusters/$id', component: ClusterPage }], '/o/acme/clusters/c1');
    expect(await screen.findByText('Cluster lab')).toBeInTheDocument();
    expect(screen.getByText('pve1: crit (0) · pve2: ok (1)')).toBeInTheDocument();
    expect(asked?.get('cluster')).toBe('c1');
    expect(asked?.get('state')).toBe('open');
  });

  it('deletes a cluster no node reports into, after saying what goes with it (fix round 2)', async () => {
    let deleted = false;
    mockApi({
      'GET /api/v1/orgs/acme': org('operator'),
      // The server's real shape for a kept cluster: no node reports (the
      // count is 0) while its last-reported members are still listed.
      'GET /api/v1/orgs/acme/clusters/c1': { ...labView, cluster: { ...labView.cluster, nodes: 0 } },
      'GET /api/v1/orgs/acme/alerts': { alerts: [] },
      'GET /api/v1/orgs/acme/clusters': { clusters: [] },
      'DELETE /api/v1/orgs/acme/clusters/c1': () => {
        deleted = true;
        return {};
      },
    });
    renderRoutes(
      [
        { path: '/clusters/$id', component: ClusterPage },
        { path: '/clusters', component: ClustersPage },
      ],
      '/o/acme/clusters/c1',
    );
    expect(await screen.findByText('No nodes reporting')).toBeInTheDocument();
    await userEvent.click(await screen.findByRole('button', { name: 'Delete cluster' }));
    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByText(/alert history, the alert routes for it and its maintenance windows/)).toBeInTheDocument();
    await userEvent.click(within(dialog).getByRole('button', { name: 'Delete cluster' }));
    await waitFor(() => expect(deleted).toBe(true));
  });

  it('offers no delete while a node reports', async () => {
    mockApi({ 'GET /api/v1/orgs/acme': org('operator'), 'GET /api/v1/orgs/acme/clusters/c1': labView });
    renderRoutes([{ path: '/clusters/$id', component: ClusterPage }], '/o/acme/clusters/c1');
    expect(await screen.findByRole('heading', { name: 'lab' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Delete cluster' })).toBeNull();
  });

  it('reports a cluster that is gone', async () => {
    mockApi({ 'GET /api/v1/orgs/acme': org('viewer') });
    renderRoutes([{ path: '/clusters/$id', component: ClusterPage }], '/o/acme/clusters/nope');
    expect(await screen.findByText(/not found|404/i)).toBeInTheDocument();
  });
});
