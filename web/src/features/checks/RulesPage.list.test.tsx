import { describe, expect, it } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { renderListPage } from '../../test/renderListPage.tsx';
import { pickOption } from '../../test/pickOption.ts';
import { acceptConfirm } from '../../test/confirmDialog.ts';
import { chooseRowAction, firstCells, hideColumn, numbered, openRow, sortBy } from '../../test/wholeList.ts';
import { RulesPage } from './RulesPage.tsx';
import { validateRulesSearch } from './rulesSearch.ts';

const PREFS = { density: 'standard', page_size: 25, lists: {} };
const org = (role: string) => ({ org: { id: 'o', name: 'Acme', slug: 'acme', role, created_at: '' } });
const rule = (name: string, over: Record<string, unknown> = {}) => ({
  id: `id-${name}`, name, enabled: true, origin: 'user', scope: 'org', check_key: 'cpu', metric: 'cpu.used_pct', severity: 'warn', mode: 'form',
  form: { metric: 'cpu.used_pct', op: '>=', value: 90 }, source: 'cpu.used_pct >= 90', for_seconds: 0, created_at: '', updated_at: '', ...over,
});

function setup(opts: { locale?: 'de'; role?: string; rules?: unknown[]; onDelete?: () => void; initial?: string } = {}) {
  mockApi({
    'GET /api/v1/auth/me/preferences': PREFS,
    'PUT /api/v1/auth/me/preferences': (req: MockRequest) => req.body,
    'GET /api/v1/orgs/acme': org(opts.role ?? 'operator'),
    'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
    'GET /api/v1/orgs/acme/rules/metrics': { metrics: [{ name: 'cpu.used_pct', check_key: 'cpu', kind: 'numeric' }] },
    'GET /api/v1/orgs/acme/rules': { rules: opts.rules ?? numbered('rule', 30).map((n) => rule(n)) },
    'DELETE /api/v1/orgs/acme/rules/id-rule30': () => {
      opts.onDelete?.();
      return {};
    },
  });
  return renderListPage({
    path: '/checks/rules', component: RulesPage, initial: opts.initial ?? '/o/acme/checks/rules', locale: opts.locale, extraSearch: (s) => ({ ...validateRulesSearch(s) }),
    others: [
      { path: '/checks', component: () => <div>CHECKS</div> },
      { path: '/checks/monitoring-groups', component: () => <div>GROUPS</div> },
      { path: '/checks/items', component: () => <div>ITEMS</div> },
      { path: '/hosts/$id', component: () => <div>HOST</div> },
    ],
  });
}

const names = () => firstCells().map((c) => c.replace(/(user|seed)$/, ''));

describe('RulesPage list', () => {

  it.each([
    ['Metric', ['b', 'c', 'a']],
    ['Severity', ['b', 'a', 'c']],
    ['Applies to', ['c', 'b', 'a']],
    ['For', ['b', 'c', 'a']],
    ['State', ['a', 'b', 'c']],
  ])('sorts by %s in the browser', async (column, order) => {
    const user = userEvent.setup();
    setup({
      rules: [
        rule('a', { metric: 'mem.used_pct', severity: 'warn', scope: 'group', group_id: 'g1', group_name: 'Web', for_seconds: 600, enabled: false }),
        rule('b', { metric: 'cpu.used_pct', severity: 'crit', for_seconds: 60 }),
        rule('c', { metric: 'disk.used_pct', severity: 'warn', scope: 'host', host_id: 'h1', host_name: 'db-1', for_seconds: 300 }),
      ],
    });
    await screen.findByText('1–3 of 3 rules');
    await sortBy(user, column);
    await waitFor(() => expect(names()).toEqual(order));
  });

  it('sorts by rule in the browser, rule9 before rule10', async () => {
    const user = userEvent.setup();
    const router = setup();
    await screen.findByText('1–25 of 30 rules');
    await sortBy(user, 'Rule');
    await waitFor(() => expect(names().slice(0, 10)).toEqual(['rule1', 'rule2', 'rule3', 'rule4', 'rule5', 'rule6', 'rule7', 'rule8', 'rule9', 'rule10']));
    expect(router.state.location.search).toMatchObject({ sort: 'name', order: 'asc' });
  });

  it('lists the newest rule first, id descending on a tie, and names the metric in a column (backlog 3.143)', async () => {
    setup({
      rules: [
        rule('old', { created_at: '2026-01-01T00:00:00Z' }),
        rule('new', { created_at: '2026-03-01T00:00:00Z', metric: 'mem.used_pct' }),
        rule('mid-a', { created_at: '2026-02-01T00:00:00Z' }),
        rule('mid-b', { created_at: '2026-02-01T00:00:00Z' }),
      ],
    });
    await screen.findByText('1–4 of 4 rules');
    expect(names()).toEqual(['new', 'mid-b', 'mid-a', 'old']);
    expect(screen.getByRole('columnheader', { name: 'Metric' })).toBeInTheDocument();
    expect(screen.getAllByText('cpu.used_pct')).toHaveLength(3);
  });

  it('orders by the parsed instant: fractional vs whole seconds, mixed offsets, unparsable last', async () => {
    setup({
      rules: [
        rule('whole', { created_at: '2026-02-01T00:00:00Z' }),
        rule('frac', { created_at: '2026-02-01T00:00:00.1Z' }),
        rule('offset', { created_at: '2026-02-01T01:00:00+01:00' }),
        rule('later', { created_at: '2026-02-01T00:30:00Z' }),
        rule('bad', { created_at: '' }),
      ],
    });
    await screen.findByText('1–5 of 5 rules');
    expect(names()).toEqual(['later', 'frac', 'whole', 'offset', 'bad']);
  });

  it('moves Edit and Delete into the row menu with the same confirmation', async () => {
    const user = userEvent.setup();
    let deleted = 0;
    setup({ onDelete: () => deleted++ });
    await screen.findByText('1–25 of 30 rules');
    expect(screen.queryByRole('button', { name: 'Delete' })).not.toBeInTheDocument();
    await chooseRowAction(user, 'rule30', 'Delete…');
    expect(await acceptConfirm(user)).toContain('Delete rule rule30?');
    await waitFor(() => expect(deleted).toBe(1));
  });

  it('gives a viewer no row menu', async () => {
    setup({ role: 'viewer' });
    await screen.findByText('1–25 of 30 rules');
    expect(screen.queryAllByRole('button', { name: /^Actions for/ })).toEqual([]);
  });

  it('opens the row\'s dialog from the row itself', async () => {
    const user = userEvent.setup();
    setup();
    await screen.findByText('1–25 of 30 rules');
    await openRow(user, 'rule30');
    expect(await screen.findByRole('dialog')).toBeInTheDocument();
  });

  it('gives a viewer a row that opens nothing', async () => {
    setup({ role: 'viewer' });
    await screen.findByText('1–25 of 30 rules');
    expect(screen.getAllByText('rule30').length).toBeGreaterThan(0);
    expect(screen.queryByRole('button', { name: 'rule30' })).not.toBeInTheDocument();
  });

  it('hides a column from the Columns menu', async () => {
    const user = userEvent.setup();
    setup();
    await screen.findByText('1–25 of 30 rules');
    await hideColumn(user, 'Severity');
    expect(screen.queryByRole('columnheader', { name: 'Severity' })).not.toBeInTheDocument();
  });

  it('pages 30 rows and follows the page size', async () => {
    const user = userEvent.setup();
    setup();
    expect(await screen.findByText('1–25 of 30 rules')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Next page' }));
    expect(await screen.findByText('26–30 of 30 rules')).toBeInTheDocument();
    await pickOption(screen, 'Rows per page', '10');
    expect(await screen.findByText('1–10 of 30 rules')).toBeInTheDocument();
  });

  it('writes the footer in German', async () => {
    setup({ locale: 'de' });
    expect(await screen.findByText('1–25 von 30 Regeln')).toBeInTheDocument();
  });

  describe('filters', () => {
    const rules = [rule('cpu-hot', { severity: 'crit' }), rule('cpu-warm'), rule('disk-full', { severity: 'crit', enabled: false, metric: 'disk.used_pct' })];

    it('reads severity and state from the URL and narrows the rows', async () => {
      setup({ rules, initial: '/o/acme/checks/rules?severity=crit&state=enabled' });
      await screen.findByText('1–1 of 1 rule');
      expect(names()).toEqual(['cpu-hot']);
      expect(screen.getByText('1 of 3 rules')).toBeInTheDocument();
    });

    it('writes the severity and the search to the URL', async () => {
      const user = userEvent.setup();
      const router = setup({ rules, initial: '/o/acme/checks/rules?page=2' });
      await screen.findByText('1–3 of 3 rules');
      await pickOption(screen, 'Filter by severity', 'crit');
      await waitFor(() => expect(router.state.location.search).toEqual({ severity: 'crit' }));
      expect(names().sort()).toEqual(['cpu-hot', 'disk-full']);
      await user.type(screen.getByRole('searchbox', { name: 'Search rules' }), 'disk');
      await waitFor(() => expect(router.state.location.search).toEqual({ severity: 'crit', q: 'disk' }));
      expect(names()).toEqual(['disk-full']);
    });
  });
});
