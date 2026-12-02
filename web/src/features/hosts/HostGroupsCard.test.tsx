import { describe, expect, it } from 'vitest';
import { render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { mockApi } from '../../test/mockApi.ts';
import { HostGroupsCard } from './HostGroupsCard.tsx';

function renderCard(canRead = true) {
  return render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <HostGroupsCard org="acme" hostId="h1" canRead={canRead} />
    </QueryClientProvider>,
  );
}

const group = (id: string, name: string, path: string[]) => ({
  id, name, selector: '', priority: 0, created_at: '', updated_at: '', depth: path.length + 1, path, member_count: 1, direct_count: 1,
});

describe('HostGroupsCard', () => {
  it('lists the host’s groups by their paths, ancestors included', async () => {
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/monitoring-groups': { groups: [group('a', 'Customer A', []), group('w', 'Web', ['Customer A'])] },
    });
    renderCard();
    expect(await screen.findByText('Customer A / Web')).toBeInTheDocument();
    expect(screen.getByText('Customer A')).toBeInTheDocument();
  });

  it('says when the host is in no group, and when the reader may not see groups', async () => {
    mockApi({ 'GET /api/v1/orgs/acme/hosts/h1/monitoring-groups': { groups: [] } });
    renderCard();
    expect(await screen.findByText('This host is in no monitoring group.')).toBeInTheDocument();
  });

  it('asks nothing without checks.read', () => {
    renderCard(false);
    expect(screen.getByText('Monitoring groups are visible to members of this organization.')).toBeInTheDocument();
  });
});
