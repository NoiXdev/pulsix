import { describe, expect, it } from 'vitest';
import { useState } from 'react';
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { pickOption } from '../../test/pickOption.ts';
import { I18nProvider } from '../../i18n/I18nProvider.tsx';
import type { ItemsSelection } from '../../api/hooks/useMetricItems.ts';
import { MetricItemsPanel } from './MetricItemsPanel.tsx';

const NOW = '2026-12-02T12:00:00Z';
const point = (value: number) => ({ at: NOW, value });

function Harness({ initial }: { initial: ItemsSelection }) {
  const [selection, setSelection] = useState(initial);
  return <MetricItemsPanel org="acme" hostId="h1" selection={selection} onChange={setSelection} />;
}

function renderPanel(initial: Partial<ItemsSelection> = {}) {
  return render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <I18nProvider>
        <Harness initial={{ check: 'network', metric: 'net.rx_bytes_per_s', range: '1h', mode: 'overlay', agg: 'sum', ...initial }} />
      </I18nProvider>
    </QueryClientProvider>,
  );
}

function mockItems(asked: URLSearchParams[], status = 200) {
  mockApi({
    'GET /api/v1/orgs/acme/settings/monitoring': {
      settings: { client_absent_days: 14, retention_days: 30, retention_max_days: 365, retention_effective_days: 30 },
    },
    'GET /api/v1/orgs/acme/hosts/h1/metrics/items': (req: MockRequest) => {
      asked.push(req.search);
      if (status !== 200) {
        return new Response(JSON.stringify({ detail: 'metric "x" of check "network" is a discrete value' }), { status, headers: { 'Content-Type': 'application/json' } });
      }
      const mode = req.search.get('mode');
      const base = { check: 'network', metric: 'net.rx_bytes_per_s', range: req.search.get('range'), mode, from: NOW, to: NOW };
      if (mode === 'aggregate') return { ...base, agg: req.search.get('agg'), total_items: 12, series: [], points: [point(60)] };
      return {
        ...base,
        total_items: 12,
        series: [
          { item: 'eth1', peak: 30, points: [point(30)] },
          { item: 'eth0', peak: 10, points: [point(10)] },
        ],
        points: [],
      };
    },
  });
}

describe('MetricItemsPanel', () => {
  it('draws each item as its own line and names the items it left out', async () => {
    const asked: URLSearchParams[] = [];
    mockItems(asked);
    renderPanel();

    expect(await screen.findByRole('img', { name: 'network net.rx_bytes_per_s, all items over the last hour, 2 lines' })).toBeInTheDocument();
    const legend = screen.getByRole('list', { name: 'Lines' });
    // Ordered by name, not by peak, so a line keeps its colour.
    expect(legend.textContent).toBe('eth0eth1');
    expect(screen.getByText('Showing the 2 items with the highest peak; 10 more items not shown.')).toBeInTheDocument();
    expect(asked[0].get('mode')).toBe('overlay');
    expect(asked[0].has('agg')).toBe(false);
    // The retention offers 30 d, not 90 d.
    expect(screen.getByRole('button', { name: '30 d' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '90 d' })).not.toBeInTheDocument();
  });

  it('combines the items with the metric’s default and another fold on request', async () => {
    const user = userEvent.setup();
    const asked: URLSearchParams[] = [];
    mockItems(asked);
    renderPanel();
    await screen.findByRole('list', { name: 'Lines' });

    await user.click(screen.getByRole('button', { name: 'Combined' }));
    expect(screen.getByRole('button', { name: 'Combined' })).toHaveAttribute('aria-pressed', 'true');
    expect(await screen.findByRole('img', { name: 'network net.rx_bytes_per_s, sum of 12 items over the last hour, 1 sample' })).toBeInTheDocument();
    expect(asked[asked.length - 1].get('agg')).toBe('sum');
    expect(screen.queryByText(/more\.$/)).not.toBeInTheDocument();

    await pickOption(screen, 'Combine with', 'Maximum');
    await waitFor(() => expect(asked[asked.length - 1].get('agg')).toBe('max'));
    expect(await screen.findByRole('img', { name: /maximum of 12 items/ })).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '24 h' }));
    await waitFor(() => expect(asked[asked.length - 1].get('range')).toBe('24h'));
  });

  it('shows the server’s refusal', async () => {
    mockItems([], 400);
    renderPanel({ range: '90d' });
    expect(await screen.findByRole('alert')).toHaveTextContent('discrete value');
    // 90 d is beyond the retention: the panel shows 7 d instead.
    expect(screen.getByRole('button', { name: '7 d' })).toHaveAttribute('aria-pressed', 'true');
  });
});
