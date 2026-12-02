import { describe, expect, it } from 'vitest';
import { render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { mockApi } from '../../test/mockApi.ts';
import { RuleConflicts } from './RuleConflicts.tsx';

function renderIt() {
  return render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <RuleConflicts org="acme" ruleId="r1" />
    </QueryClientProvider>,
  );
}

const ref = (id: string, path: string[]) => ({ rule_id: id, name: id, group_id: id, group_path: path, expression: 'x', for_seconds: 0, enabled: true });

describe('RuleConflicts', () => {
  it('names each host where the rule ties with another group’s', async () => {
    mockApi({
      'GET /api/v1/orgs/acme/rules/r1/conflicts': { hosts: [{ id: 'h1', name: 'web-1', with: [ref('r1', ['A']), ref('r2', ['B', 'C'])] }] },
    });
    renderIt();
    expect(await screen.findByText('web-1: tied with B / C')).toBeInTheDocument();
    expect(screen.getByText('Conflict')).toBeInTheDocument();
  });

  it('says when there is none', async () => {
    mockApi({ 'GET /api/v1/orgs/acme/rules/r1/conflicts': { hosts: [] } });
    renderIt();
    expect(await screen.findByText(/No host of this group/)).toBeInTheDocument();
  });
});
