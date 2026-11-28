import { describe, expect, it } from 'vitest';
import { renderHook, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import type { ReactNode } from 'react';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { useOpenAlertCount } from './useAlerts.ts';

function wrapper() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return ({ children }: { children: ReactNode }) => <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
}

describe('useOpenAlertCount', () => {
  it('counts open, unacknowledged, unmuted alerts from the page total', async () => {
    let seen: URLSearchParams | undefined;
    mockApi({
      'GET /api/v1/orgs/acme/alerts': (req: MockRequest) => {
        seen = req.search;
        return { alerts: [], next_cursor: '', total: 4 };
      },
    });
    const { result } = renderHook(() => useOpenAlertCount('acme'), { wrapper: wrapper() });
    await waitFor(() => expect(result.current).toBe(4));
    expect(seen?.get('state')).toBe('open');
    expect(seen?.get('acknowledged')).toBe('false');
    expect(seen?.get('muted')).toBe('false');
    // Page mode: only there is the muted filter applied before the total.
    expect(seen?.get('page')).toBe('1');
  });

  it('reads a missing total as nothing open', async () => {
    mockApi({ 'GET /api/v1/orgs/acme/alerts': { alerts: [], next_cursor: '' } });
    const { result } = renderHook(() => useOpenAlertCount('acme'), { wrapper: wrapper() });
    await waitFor(() => expect(result.current).toBe(0));
  });

  it('asks nothing while disabled', async () => {
    let asked = false;
    mockApi({
      'GET /api/v1/orgs/acme/alerts': () => {
        asked = true;
        return { alerts: [], next_cursor: '', total: 1 };
      },
    });
    const { result } = renderHook(() => useOpenAlertCount('acme', { enabled: false }), { wrapper: wrapper() });
    await new Promise((r) => setTimeout(r, 20));
    expect(result.current).toBeUndefined();
    expect(asked).toBe(false);
  });
});
