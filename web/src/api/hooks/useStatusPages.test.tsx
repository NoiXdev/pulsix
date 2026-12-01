import type { ReactNode } from 'react';
import { describe, expect, it, vi } from 'vitest';
import { act, renderHook } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { mockApi } from '../../test/mockApi.ts';
import { useDeleteStatusPage, useUpdateStatusPage } from './useStatusPages.ts';

function setup() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const invalidated = vi.spyOn(qc, 'invalidateQueries');
  const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
  return { invalidated, wrapper };
}

// The maintenance list names the pages a public window is announced on
// (plan 5A-3 R7, fix round 1 R19): renaming or deleting a page refreshes it.
describe('status page writes refresh the maintenance windows', () => {
  const cases: [string, () => () => Promise<unknown>][] = [
    ['update', () => {
      const m = useUpdateStatusPage('acme', 'p1');
      return () => m.mutateAsync({ name: 'Renamed', slug: 'renamed', description: '', language: 'en', timezone: 'UTC', published: false });
    }],
    ['delete', () => {
      const m = useDeleteStatusPage('acme');
      return () => m.mutateAsync('p1');
    }],
  ];
  it.each(cases)('%s', async (_name, hook) => {
    mockApi({ 'PUT /api/v1/orgs/acme/status-pages/p1': { page: { id: 'p1' } }, 'DELETE /api/v1/orgs/acme/status-pages/p1': {} });
    const { invalidated, wrapper } = setup();
    const { result } = renderHook(hook, { wrapper });
    await act(async () => {
      await result.current();
    });
    expect(invalidated).toHaveBeenCalledWith({ queryKey: ['maintenance-windows', 'acme'] });
  });
});
