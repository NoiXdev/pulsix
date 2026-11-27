import { describe, expect, it } from 'vitest';
import { screen } from '@testing-library/react';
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

  it('reports a cluster that is gone', async () => {
    mockApi({ 'GET /api/v1/orgs/acme': org('viewer') });
    renderRoutes([{ path: '/clusters/$id', component: ClusterPage }], '/o/acme/clusters/nope');
    expect(await screen.findByText(/not found|404/i)).toBeInTheDocument();
  });
});
