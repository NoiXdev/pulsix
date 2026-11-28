import { describe, expect, it, vi } from 'vitest';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { ToastProvider } from '../../ui/toast.tsx';
import { ConfirmProvider } from '../../ui/confirm.tsx';
import { expandChecks } from '../../test/expandChecks.ts';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { HostChecksCard, ManageChecksLink } from './HostChecksCard.tsx';

const NOW = '2026-09-27T12:00:00Z';

const check = (over: Record<string, unknown> = {}) => ({
  definition_id: 'd1',
  key: 'cpu',
  plugin: 'cpu',
  params: {},
  interval_seconds: 60,
  enabled: true,
  origin: 'seed',
  source: 'org',
  values: [],
  ...over,
});

/** The three sources a check can win at, one each, with one value apiece:
 * a whole-host numeric metric, a per-item numeric metric, and a discrete
 * one carried as a label. */
const THREE_SOURCES = {
  host_id: 'h1',
  monitored: true,
  checks: [
    check({ values: [{ item: '', metric: 'usage_percent', value: 12.5, at: NOW, stale: false, state: null, flapping: false }] }),
    check({
      definition_id: 'd2',
      key: 'disk',
      plugin: 'disk',
      interval_seconds: 300,
      source: 'group',
      source_id: 'g1',
      source_name: 'Web tier',
      values: [{ item: '/var', metric: 'used_percent', value: 81.25, at: NOW, stale: false, state: null, flapping: false }],
    }),
    check({
      definition_id: 'd3',
      key: 'nginx',
      plugin: 'service',
      interval_seconds: 30,
      origin: 'custom',
      source: 'host',
      source_id: 'h1',
      source_name: 'web-1',
      values: [{ item: 'nginx.service', metric: 'state', label: 'active', at: NOW, stale: false, state: null, flapping: false }],
    }),
  ],
};

/**
 * `retry` is the QueryClient default the card's own hooks have to override
 * to matter. Left at false — the value every other test here wants — a
 * missing `retry: false` on useHostMetric would be invisible, because the
 * client would already be doing it. One test raises it on purpose.
 */
async function renderCard(canRead = true, canWrite = true, retry: number | boolean = false, expectTable = true) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry } } });
  const rootRoute = createRootRoute();
  const orgRoute = createRoute({ getParentRoute: () => rootRoute, path: '/o/$org' });
  const checksRoute = createRoute({ getParentRoute: () => orgRoute, path: '/checks', component: () => <div>CHECKS PAGE</div> });
  const hostRoute = createRoute({
    getParentRoute: () => orgRoute,
    path: '/hosts/$id',
    // ManageChecksLink sits beside the host page's Checks section title;
    // rendered together here as the page renders them.
    component: () => (
      <>
        <ManageChecksLink org="acme" canWrite={canWrite} />
        <HostChecksCard org="acme" hostId="h1" canRead={canRead} canWrite={canWrite} />
      </>
    ),
  });
  const router = createRouter({
    routeTree: rootRoute.addChildren([orgRoute.addChildren([checksRoute, hostRoute])]),
    history: createMemoryHistory({ initialEntries: ['/o/acme/hosts/h1'] }),
  });
  const view = render(
    <QueryClientProvider client={qc}>
      <ToastProvider>
        <ConfirmProvider>
          <RouterProvider router={router} />
        </ConfirmProvider>
      </ToastProvider>
    </QueryClientProvider>,
  );
  await expandChecks({ expectTable });
  return view;
}

/** The list item for one check, anchored on its own heading so a metric
 * name that repeats across checks cannot be matched in the wrong block. */
const block = (key: string) => within(screen.getByRole('heading', { name: key }).closest('tbody') as HTMLElement);

/** The list item for one metric inside a check's block. */
const row = (key: string, metric: string) => within(block(key).getByText(metric).closest('li') as HTMLElement);

describe('HostChecksCard', () => {
  it('renders each check with the scope it is inherited from and its current values', async () => {
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/checks': THREE_SOURCES,
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
    });
    await renderCard();

    expect(await screen.findByRole('heading', { name: 'cpu' })).toBeInTheDocument();

    // The source is rendered as the scope itself — never as the raw id the
    // envelope carries.
    expect(block('cpu').getByText('Organization')).toBeInTheDocument();
    expect(block('disk').getByText('Web tier')).toBeInTheDocument();
    expect(block('nginx').getByText('This host')).toBeInTheDocument();

    // Each check's own interval, not a shared default.
    expect(block('cpu').getByText('every 1 min')).toBeInTheDocument();
    expect(block('disk').getByText('every 5 min')).toBeInTheDocument();
    expect(block('nginx').getByText('every 30 s')).toBeInTheDocument();

    // Current values: two numeric, one discrete.
    expect(row('cpu', 'usage_percent').getByText('12.5')).toBeInTheDocument();
    expect(row('disk', '/var used_percent').getByText('81.25')).toBeInTheDocument();
    expect(row('nginx', 'nginx.service state').getByText('active')).toBeInTheDocument();
  });

  it('warns on a check whose secret the agent did not report, and only on that one', async () => {
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/checks': {
        host_id: 'h1',
        monitored: true,
        checks: [check({ key: 'mysql', plugin: 'mysql', missing_secret: 'db-prod' }), check({ definition_id: 'd2', key: 'disk' })],
      },
    });
    await renderCard();
    expect(await screen.findByRole('heading', { name: 'mysql' })).toBeInTheDocument();
    expect(await block('mysql').findByText('Secret db-prod is not defined in agent.yaml on this host.')).toBeInTheDocument();
    expect(block('disk').queryByText(/is not defined/)).not.toBeInTheDocument();
  });

  it('points a probed check’s missing secret to the organization’s secrets, not agent.yaml (backlog 3.13d)', async () => {
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/checks': {
        host_id: 'h1',
        monitored: true,
        checks: [
          check({ key: 'sw', plugin: 'snmp', params: { secret: 'sw-core', interfaces: true }, missing_secret: 'sw-core' }),
          check({ definition_id: 'd2', key: 'pg', plugin: 'postgres', missing_secret: 'db-main' }),
        ],
      },
    });
    await renderCard();
    expect(await screen.findByRole('heading', { name: 'sw' })).toBeInTheDocument();
    expect(
      await block('sw').findByText('Secret sw-core is not defined in this organization’s secrets (Settings → Secrets).'),
    ).toBeInTheDocument();
    expect(block('sw').queryByText(/agent\.yaml/)).not.toBeInTheDocument();
    expect(block('pg').getByText('Secret db-main is not defined in agent.yaml on this host.')).toBeInTheDocument();
  });

  it('offers a graph for numeric metrics only', async () => {
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/checks': THREE_SOURCES,
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
    });
    await renderCard();

    expect(await screen.findByRole('button', { name: 'Graph cpu usage_percent' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Graph disk /var used_percent' })).toBeInTheDocument();
    // A discrete metric has no series at all: GET /hosts/{id}/metrics
    // refuses it with a 400, so the card must not offer a control whose
    // only possible outcome is that error.
    expect(screen.queryByRole('button', { name: /Graph nginx/ })).not.toBeInTheDocument();
  });

  it('renders a collection error as the failure, and keeps the graph to the history behind it', async () => {
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/orgs/acme/hosts/h1/checks': {
        host_id: 'h1',
        monitored: true,
        checks: [
          check({
            values: [
              // The shape the server can actually produce: an error row
              // carries neither value nor label (migration 00044's CHECK
              // on check_current, and UpsertCheckCurrent writing
              // EXCLUDED.value wholesale). The previous fixture put 91.2
              // beside the error and asserted it was not rendered — an
              // assertion that could never fail, about a row the database
              // forbids.
              { item: '', metric: 'usage_percent', error: 'read /proc/stat: permission denied', at: NOW, stale: true, state: null, flapping: false },
            ],
          }),
        ],
      },
    });
    await renderCard();

    expect(await screen.findByText('collection failed')).toBeInTheDocument();
    expect(row('cpu', 'usage_percent').getByText('read /proc/stat: permission denied')).toBeInTheDocument();
    // Nothing numeric is invented in place of the missing reading.
    expect(row('cpu', 'usage_percent').queryByText('—')).not.toBeInTheDocument();
    // And the button that reaches the samples survives the incident: GET
    // /hosts/{id}/metrics answers this tuple with its points while the
    // latest collection is failing, which is precisely when an operator
    // wants to see the line into the failure.
    expect(screen.getByRole('button', { name: 'Graph cpu usage_percent' })).toBeInTheDocument();
  });

  it('offers no graph for a discrete check whose collection is failing either', async () => {
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/orgs/acme/hosts/h1/checks': {
        host_id: 'h1',
        monitored: true,
        checks: [
          check({
            key: 'nginx',
            plugin: 'service',
            values: [{ item: 'nginx.service', metric: 'state', error: 'dbus: connection refused', at: NOW, stale: true, state: null, flapping: false }],
          }),
        ],
      },
    });
    await renderCard();

    // An error row looks the same whatever produced it, so the plugin is
    // what decides: a service check has labels behind it, never a series,
    // and a graph opened on one has nothing to draw.
    expect(await screen.findByText('collection failed')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Graph/ })).not.toBeInTheDocument();
  });

  // Backlog 3.12b: a stale item row offers Forget; a fresh one does not
  // (forgetting it would undo itself within one interval). Whole-host
  // metrics are not items and carry no row action; a viewer has no
  // checks.write to spend on it. Items the check no longer asks for never
  // reach the card (the server's stillAsked), so stale is the only case.
  it('offers Forget once per item, only when every value of it is stale, and only with checks.write', async () => {
    const STALE_AND_FRESH = {
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/orgs/acme/hosts/h1/checks': {
        host_id: 'h1',
        monitored: true,
        checks: [
          check({ values: [{ item: '', metric: 'usage_percent', value: 1, at: NOW, stale: true, state: null, flapping: false }] }),
          check({
            definition_id: 'd2',
            key: 'disk',
            plugin: 'disk',
            values: [
              { item: '/old', metric: 'used_percent', value: 5, at: NOW, stale: true, state: null, flapping: false },
              { item: '/old', metric: 'free_bytes', value: 9, at: NOW, stale: true, state: null, flapping: false },
              { item: '/mix', metric: 'used_percent', value: 7, at: NOW, stale: true, state: null, flapping: false },
              { item: '/mix', metric: 'free_bytes', value: 8, at: NOW, stale: false, state: null, flapping: false },
              { item: '/var', metric: 'used_percent', value: 6, at: NOW, stale: false, state: null, flapping: false },
            ],
          }),
        ],
      },
    };
    mockApi(STALE_AND_FRESH);
    const first = await renderCard();

    expect(await screen.findByRole('heading', { name: 'disk' })).toBeInTheDocument();
    // One button for the whole item, on its first row, though both of its
    // metrics are stale.
    expect(screen.getAllByRole('button', { name: 'Forget disk /old' })).toHaveLength(1);
    expect(row('disk', '/old used_percent').getByRole('button', { name: 'Forget disk /old' })).toBeInTheDocument();
    // One stale metric of a live item does not make the item gone.
    expect(screen.queryByRole('button', { name: 'Forget disk /mix' })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Forget disk /var' })).not.toBeInTheDocument();
    expect(row('cpu', 'usage_percent').queryByRole('button', { name: /Forget/ })).not.toBeInTheDocument();
    first.unmount();

    await renderCard(true, false);
    expect(await screen.findByRole('heading', { name: 'disk' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Forget/ })).not.toBeInTheDocument();
  });

  it('forgets after confirmation and reads the host checks again', async () => {
    const user = userEvent.setup();
    let forgotten = false;
    let reads = 0;
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/orgs/acme/hosts/h1/checks': () => {
        reads++;
        return {
          host_id: 'h1',
          monitored: true,
          checks: [
            check({
              definition_id: 'd2',
              key: 'disk',
              plugin: 'disk',
              values: forgotten ? [] : [{ item: '/old', metric: 'used_percent', value: 5, at: NOW, stale: true, state: null, flapping: false }],
            }),
          ],
        };
      },
      'DELETE /api/v1/orgs/acme/hosts/h1/items': (req: MockRequest) => {
        forgotten = req.search.get('check_key') === 'disk' && req.search.get('item') === '/old';
        return new Response(null, { status: 204 });
      },
    });
    await renderCard();

    await user.click(await screen.findByRole('button', { name: 'Forget disk /old' }));
    const dialog = await screen.findByRole('dialog', { name: 'Forget /old?' });
    await user.click(within(dialog).getByRole('button', { name: 'Forget' }));

    await waitFor(() => expect(screen.queryByText('/old used_percent')).not.toBeInTheDocument());
    expect(forgotten).toBe(true);
    expect(reads).toBeGreaterThanOrEqual(2);
  });

  it('marks exactly what the server calls stale, never what the timestamps suggest', async () => {
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/orgs/acme/hosts/h1/checks': {
        host_id: 'h1',
        monitored: true,
        checks: [
          check({
            // Deliberately the inverse of what any client-side rule would
            // conclude. On a 60 s check, "older than three intervals"
            // arithmetic over these two readings says load1 (an hour old)
            // is stale and usage_percent (the newest) is not — the exact
            // opposite of the flags below. Only code that renders the
            // server's answer can pass both assertions; a recomputation
            // fails them both, which the previous fixture (whose
            // timestamps happened to agree with the arithmetic) could not
            // detect.
            values: [
              { item: '', metric: 'usage_percent', value: 12.5, at: NOW, stale: true, state: null, flapping: false },
              { item: '', metric: 'load1', value: 0.4, at: '2026-09-27T11:00:00Z', stale: false, state: null, flapping: false },
            ],
          }),
        ],
      },
    });
    await renderCard();

    expect(await screen.findByRole('heading', { name: 'cpu' })).toBeInTheDocument();
    expect(row('cpu', 'usage_percent').getByText('stale')).toBeInTheDocument();
    // A stale reading is still the last thing the host said, so it stays on
    // screen — marked, not hidden.
    expect(row('cpu', 'usage_percent').getByText('12.5')).toBeInTheDocument();
    expect(row('cpu', 'load1').queryByText('stale')).not.toBeInTheDocument();
  });

  it('renders each of the four rule-engine states with its own label, plus "not yet evaluated" for a tuple with no state row', async () => {
    // The five markers a colour-blind operator (or a black-and-white
    // screenshot) must be able to tell apart from text alone — colour is
    // never the only carrier (v0.3b-2 spec).
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/orgs/acme/hosts/h1/checks': {
        host_id: 'h1',
        monitored: true,
        checks: [
          check({
            values: [
              { item: '', metric: 'a_metric', value: 1, at: NOW, stale: false, state: 'ok', flapping: false },
              { item: '', metric: 'b_metric', value: 1, at: NOW, stale: false, state: 'warn', flapping: false },
              { item: '', metric: 'c_metric', value: 1, at: NOW, stale: false, state: 'crit', flapping: false },
              { item: '', metric: 'd_metric', value: 1, at: NOW, stale: false, state: 'unknown', flapping: false },
              { item: '', metric: 'e_metric', value: 1, at: NOW, stale: false, state: null, flapping: false },
            ],
          }),
        ],
      },
    });
    await renderCard();

    expect(await screen.findByRole('heading', { name: 'cpu' })).toBeInTheDocument();
    expect(row('cpu', 'a_metric').getByText('ok')).toBeInTheDocument();
    expect(row('cpu', 'b_metric').getByText('warn')).toBeInTheDocument();
    expect(row('cpu', 'c_metric').getByText('crit')).toBeInTheDocument();
    expect(row('cpu', 'd_metric').getByText('unknown')).toBeInTheDocument();
    // Never rendered as "ok" — a tuple the rule engine has not looked at
    // yet is not a clean bill of health.
    expect(row('cpu', 'e_metric').getByText('not yet evaluated')).toBeInTheDocument();
    expect(row('cpu', 'e_metric').queryByText('ok')).not.toBeInTheDocument();
  });

  it('flags a flapping tuple beside its state, not instead of it', async () => {
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/orgs/acme/hosts/h1/checks': {
        host_id: 'h1',
        monitored: true,
        checks: [
          check({
            values: [{ item: '', metric: 'usage_percent', value: 12.5, at: NOW, stale: false, state: 'warn', flapping: true }],
          }),
        ],
      },
    });
    await renderCard();

    expect(await screen.findByText('flapping')).toBeInTheDocument();
    // The flag is additional information, not a replacement for the state
    // it decorates.
    expect(row('cpu', 'usage_percent').getByText('warn')).toBeInTheDocument();
  });

  it('says nothing about flapping for a stable tuple', async () => {
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/orgs/acme/hosts/h1/checks': {
        host_id: 'h1',
        monitored: true,
        checks: [
          check({
            values: [{ item: '', metric: 'usage_percent', value: 12.5, at: NOW, stale: false, state: 'ok', flapping: false }],
          }),
        ],
      },
    });
    await renderCard();

    expect(await screen.findByRole('heading', { name: 'cpu' })).toBeInTheDocument();
    expect(screen.queryByText('flapping')).not.toBeInTheDocument();
  });

  // backlog 3.36: a stopped evaluator leaves a verdict exactly where it
  // was while fresh samples keep arriving — `stale` (the reading) and
  // `state_stale` (the verdict) are independent flags, and only the
  // server can compute the second one (it alone knows the check's
  // resolved interval). The marker is a Pill with its own text ("stale
  // verdict"), not a colour change, so it reads in a black-and-white
  // screenshot exactly like `stale` already does.
  it('marks a stale verdict distinctly from a stale reading', async () => {
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/orgs/acme/hosts/h1/checks': {
        host_id: 'h1',
        monitored: true,
        checks: [
          check({
            values: [
              {
                item: '',
                metric: 'usage_percent',
                value: 12.5,
                at: NOW,
                stale: false,
                state: 'crit',
                since: '2026-09-27T10:00:00Z',
                evaluated_at: '2026-09-27T10:40:00Z',
                state_stale: true,
                flapping: false,
              },
              {
                item: '',
                metric: 'load1',
                value: 0.4,
                at: NOW,
                stale: false,
                state: 'ok',
                since: NOW,
                evaluated_at: NOW,
                state_stale: false,
                flapping: false,
              },
            ],
          }),
        ],
      },
    });
    await renderCard();

    expect(await screen.findByRole('heading', { name: 'cpu' })).toBeInTheDocument();
    // The reading itself is fresh — no "stale" pill — while the verdict is
    // marked old, proving the two are read from independent flags rather
    // than one driving the other.
    expect(row('cpu', 'usage_percent').queryByText('stale')).not.toBeInTheDocument();
    expect(row('cpu', 'usage_percent').getByText('stale verdict')).toBeInTheDocument();
    expect(row('cpu', 'usage_percent').getByText('crit')).toBeInTheDocument();
    // A tuple whose verdict is current carries no such marker.
    expect(row('cpu', 'load1').queryByText('stale verdict')).not.toBeInTheDocument();
  });

  it('opens the deciding rule for the value on screen from that value’s own row', async () => {
    // The explainability question an operator asks — "which rule decided
    // THIS number" — about the value already in front of them, not from a
    // second list they have to scan (review round 1, "the effective-rules
    // panel's shape").
    mockApi({
      'GET /api/v1/orgs/acme/monitoring-groups': {
        groups: [{ id: 'g1', name: 'Web tier', selector: 'role=web', priority: 10, created_at: '', updated_at: '' }],
      },
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': {
        effective: [
          {
            check_key: 'cpu',
            item: '',
            metric: 'usage_percent',
            severity: 'warn',
            observed: true,
            winner: {
              id: 'r1', name: 'Host override', enabled: true, origin: 'user', scope: 'host', host_id: 'h1',
              check_key: 'cpu', metric: 'usage_percent', severity: 'warn', mode: 'form',
              form: { metric: 'usage_percent', op: '>=', value: 90 }, source: 'usage_percent >= 90',
              for_seconds: 0, created_at: '', updated_at: '',
            },
            shadowed: [
              {
                id: 'r2', name: 'Web tier warning', enabled: true, origin: 'user', scope: 'group', group_id: 'g1',
                check_key: 'cpu', metric: 'usage_percent', severity: 'warn', mode: 'form',
                form: { metric: 'usage_percent', op: '>=', value: 80 }, source: 'usage_percent >= 80',
                for_seconds: 0, created_at: '', updated_at: '',
              },
            ],
          },
        ],
      },
      'GET /api/v1/orgs/acme/hosts/h1/checks': THREE_SOURCES,
    });
    await renderCard();

    const toggle = await screen.findByRole('button', { name: 'Rules for cpu usage_percent' });
    expect(screen.queryByText('Host override')).not.toBeInTheDocument();

    await userEvent.click(toggle);

    expect(await screen.findByText('Host override')).toBeInTheDocument();
    expect(screen.getByText('Host')).toBeInTheDocument();
    expect(screen.getByText(/1 shadowed/)).toBeInTheDocument();
    // A metric with nothing behind it (disk, nginx in THREE_SOURCES) offers
    // no such control at all — nothing to explain.
    expect(screen.queryByRole('button', { name: /Rules for disk/ })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Rules for nginx/ })).not.toBeInTheDocument();
  });

  it('closes the rule disclosure on a second click, and keeps the value’s own state and graph controls untouched', async () => {
    mockApi({
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': {
        effective: [
          {
            check_key: 'cpu',
            item: '',
            metric: 'usage_percent',
            severity: 'warn',
            observed: true,
            winner: {
              id: 'r1', name: 'Host override', enabled: true, origin: 'user', scope: 'host', host_id: 'h1',
              check_key: 'cpu', metric: 'usage_percent', severity: 'warn', mode: 'form',
              form: { metric: 'usage_percent', op: '>=', value: 90 }, source: 'usage_percent >= 90',
              for_seconds: 0, created_at: '', updated_at: '',
            },
            shadowed: [],
          },
        ],
      },
      'GET /api/v1/orgs/acme/hosts/h1/checks': THREE_SOURCES,
    });
    await renderCard();

    const toggle = await screen.findByRole('button', { name: 'Rules for cpu usage_percent' });
    await userEvent.click(toggle);
    expect(await screen.findByText('Host override')).toBeInTheDocument();

    await userEvent.click(toggle);
    expect(screen.queryByText('Host override')).not.toBeInTheDocument();
    // The rest of the row is unaffected by opening or closing this panel.
    expect(screen.getByText('12.5')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Graph cpu usage_percent' })).toBeInTheDocument();
  });

  it('names a skewed host clock rather than leaving every reading amber without a cause', async () => {
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/orgs/acme/hosts/h1/checks': {
        host_id: 'h1',
        monitored: true,
        // Measured at ingest: this host's clock runs four minutes behind
        // the manager's. Its readings are accepted (the window is an hour
        // wide) and then marked stale for ever (three 60 s intervals),
        // with the agent connected and perfectly healthy.
        clock_offset_seconds: 243.7,
        checks: [check({ values: [{ item: '', metric: 'usage_percent', value: 12.5, at: NOW, stale: true, state: null, flapping: false }] })],
      },
    });
    await renderCard();

    expect(await screen.findByText(/clock is about 4 min behind/)).toBeInTheDocument();
    // The stale badge stays: the server's verdict is not overridden, only
    // explained.
    expect(row('cpu', 'usage_percent').getByText('stale')).toBeInTheDocument();
  });

  it('says nothing about a clock on a host nobody is monitoring', async () => {
    // With nothing being measured there are no readings on the card for a
    // clock to have skewed, so the note is gated on `monitored` — and the
    // gate was held by nothing: deleting it passed every test here,
    // because every other envelope in this file is monitored. The offset
    // is the same four minutes the monitored case renders.
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/orgs/acme/hosts/h1/checks': {
        host_id: 'h1',
        monitored: false,
        clock_offset_seconds: 243.7,
        checks: [check({ values: [{ item: '', metric: 'usage_percent', value: 12.5, at: NOW, stale: true, state: null, flapping: false }] })],
      },
    });
    await renderCard();

    expect(await screen.findByText(/not being monitored/)).toBeInTheDocument();
    expect(screen.queryByText(/clock is about/)).not.toBeInTheDocument();
  });

  it('says nothing about a clock nobody measured, and nothing about a punctual one', async () => {
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/orgs/acme/hosts/h1/checks': THREE_SOURCES,
    });
    const { unmount } = await renderCard();
    expect(await screen.findByRole('heading', { name: 'cpu' })).toBeInTheDocument();
    // No measurement in the envelope at all — a manager that has ingested
    // nothing from this host. Absence is not "this clock is fine".
    expect(screen.queryByText(/clock is about/)).not.toBeInTheDocument();
    unmount();

    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/orgs/acme/hosts/h1/checks': { ...THREE_SOURCES, clock_offset_seconds: 0.8 },
    });
    await renderCard();
    expect(await screen.findByRole('heading', { name: 'cpu' })).toBeInTheDocument();
    expect(screen.queryByText(/clock is about/)).not.toBeInTheDocument();
  });

  describe('the agent\'s latest loss of check results (backlog 3.27)', () => {
    const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();
    const withLoss = (loss: unknown, monitored = true) =>
      mockApi({
        'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
        'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
        'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
        'GET /api/v1/orgs/acme/hosts/h1/checks': { ...THREE_SOURCES, monitored },
        'GET /api/v1/orgs/acme/hosts/h1/agent': {
          agent: {
            host_id: 'h1', host_name: 'web-1', agent_name: 'web-1', status: 'online', last_seen: ago(0),
            version: 'v0.6', created_at: '', last_check_loss: loss,
          },
        },
      });

    it('names the gap beside the readings it cost', async () => {
      withLoss({ count: 1200, oldest: ago(90), newest: ago(70) });
      await renderCard();
      expect(await screen.findByText(/The agent dropped 1,200 check results it could not deliver/)).toBeInTheDocument();
      expect(screen.getByText(/the graphs have a gap there/)).toBeInTheDocument();
    });

    it('says nothing for an agent without a loss, or with one over 30 days old', async () => {
      withLoss(undefined);
      const { unmount } = await renderCard();
      expect(await screen.findByRole('heading', { name: 'cpu' })).toBeInTheDocument();
      expect(screen.queryByText(/The agent dropped/)).not.toBeInTheDocument();
      unmount();

      withLoss({ count: 5, oldest: ago(31 * 24 * 60 + 10), newest: ago(31 * 24 * 60) });
      await renderCard();
      expect(await screen.findByRole('heading', { name: 'cpu' })).toBeInTheDocument();
      expect(screen.queryByText(/The agent dropped/)).not.toBeInTheDocument();
    });
  });

  it('distinguishes a host with nothing configured from one nobody is watching', async () => {
    // Three states share one card, and the empty list is the one that reads
    // like a bug when it is silent.
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/orgs/acme/hosts/h1/checks': { host_id: 'h1', monitored: true, checks: [] },
    });
    const { unmount } = await renderCard(true, true, false, false);

    expect(await screen.findByText('No checks resolve for this host yet.')).toBeInTheDocument();
    expect(screen.queryByText(/not being monitored/)).not.toBeInTheDocument();
    unmount();

    // `checks` is typed `HostCheckDTO[] | null` by the generated schema —
    // Go's nil slice reaches the SPA as JSON null, not [].
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/orgs/acme/hosts/h1/checks': { host_id: 'h1', monitored: false, checks: null },
    });
    await renderCard(true, true, false, false);

    expect(await screen.findByText(/This host is not being monitored/)).toBeInTheDocument();
    expect(screen.getByText('No checks resolve for this host yet.')).toBeInTheDocument();
  });

  it('lists a check the winning scope turned off, marked as off', async () => {
    // "false means the winning scope turned this check off; it is listed so
    // the GUI can show where" — dropping the row instead would hide the
    // override that did it.
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/orgs/acme/hosts/h1/checks': {
        host_id: 'h1',
        monitored: true,
        checks: [check({ enabled: false, source: 'group', source_name: 'Web tier', values: [] })],
      },
    });
    await renderCard();

    expect(await screen.findByRole('heading', { name: 'cpu' })).toBeInTheDocument();
    expect(block('cpu').getByText('disabled')).toBeInTheDocument();
    expect(block('cpu').getByText('Web tier')).toBeInTheDocument();
    expect(block('cpu').getByText('No reading yet.')).toBeInTheDocument();
  });

  // Backlog 3.5a: a check defined in the host's own agent.yaml has no
  // definition behind it — nothing on the card may edit, disable, override
  // or point at one — while what acts on its values (Forget, the graph, the
  // rules that judge it) works as for any check.
  it('shows a check defined on the host without any definition control, and keeps its values’ actions', async () => {
    const local = (key: string, values: unknown[]) => {
      const c: Record<string, unknown> = check({ key, plugin: 'disk', origin: 'local', source: 'local', values });
      delete c.definition_id;
      return c;
    };
    const errors = vi.spyOn(console, 'error');
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': {
        effective: [
          {
            check_key: 'data-disk',
            item: '/data',
            metric: 'used_percent',
            severity: 'warn',
            observed: true,
            winner: {
              id: 'r1', name: 'Data disk filling', enabled: true, origin: 'user', scope: 'host', host_id: 'h1',
              check_key: 'data-disk', metric: 'used_percent', severity: 'warn', mode: 'form',
              form: { metric: 'used_percent', op: '>=', value: 90 }, source: 'used_percent >= 90',
              for_seconds: 0, created_at: '', updated_at: '',
            },
            shadowed: [],
          },
        ],
      },
      'GET /api/v1/orgs/acme/hosts/h1/checks': {
        host_id: 'h1',
        monitored: true,
        checks: [
          check(),
          local('data-disk', [{ item: '/data', metric: 'used_percent', value: 93, at: NOW, stale: true, state: 'crit', flapping: false, state_stale: false, ignored: false }]),
          local('scratch-disk', []),
        ],
      },
    });
    await renderCard();

    expect(await screen.findByRole('heading', { name: 'data-disk' })).toBeInTheDocument();
    // Two local checks, neither with an id: both render, each once.
    expect(screen.getAllByRole('heading', { name: 'scratch-disk' })).toHaveLength(1);
    expect(errors.mock.calls.flat().join(' ')).not.toMatch(/unique "key"/);
    errors.mockRestore();

    for (const key of ['data-disk', 'scratch-disk']) {
      expect(block(key).getByText('Defined on the host')).toBeInTheDocument();
      expect(block(key).queryByRole('link')).not.toBeInTheDocument();
      expect(block(key).queryByText('disabled')).not.toBeInTheDocument();
      expect(block(key).queryByRole('button', { name: /edit|disable|override/i })).not.toBeInTheDocument();
    }

    const values = row('data-disk', '/data used_percent');
    expect(values.getByRole('button', { name: 'Forget data-disk /data' })).toBeInTheDocument();
    expect(values.getByRole('button', { name: 'Graph data-disk /data used_percent' })).toBeInTheDocument();
    await userEvent.click(values.getByRole('button', { name: 'Rules for data-disk /data used_percent' }));
    expect(await screen.findByText('Data disk filling')).toBeInTheDocument();
  });

  it('renders a load average at two decimals rather than the float it arrived as', async () => {
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/orgs/acme/hosts/h1/checks': {
        host_id: 'h1',
        monitored: true,
        checks: [check({ values: [{ item: '', metric: 'load1', value: 1 / 3, at: NOW, stale: false, state: null, flapping: false }] })],
      },
    });
    await renderCard();

    expect(await screen.findByText('0.33')).toBeInTheDocument();
    expect(screen.queryByText('0.3333333333333333')).not.toBeInTheDocument();
  });

  it('says an unmonitored host is not being watched instead of listing values that look live', async () => {
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/orgs/acme/hosts/h1/checks': {
        host_id: 'h1',
        // The effective set does not depend on the flag: these checks WOULD
        // apply, but nothing runs them.
        monitored: false,
        checks: [check({ values: [{ item: '', metric: 'usage_percent', value: 12.5, at: NOW, stale: false, state: null, flapping: false }] })],
      },
    });
    await renderCard();

    expect(await screen.findByText(/This host is not being monitored/)).toBeInTheDocument();
    // The set is still shown, as the set that would apply — but with no
    // reading and no graph, because neither would mean anything.
    expect(screen.getByRole('heading', { name: 'cpu' })).toBeInTheDocument();
    expect(screen.queryByText('12.5')).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Graph/ })).not.toBeInTheDocument();
  });

  it('asks for a 1 h window first and re-reads the series when the range changes', async () => {
    const user = userEvent.setup();
    const asked: Array<Record<string, string>> = [];
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/orgs/acme/hosts/h1/checks': THREE_SOURCES,
      'GET /api/v1/orgs/acme/hosts/h1/metrics': (req: MockRequest) => {
        const q = Object.fromEntries(req.search.entries());
        asked.push(q);
        return {
          check: q.check,
          item: q.item ?? '',
          metric: q.metric,
          range: q.range,
          from: NOW,
          to: NOW,
          points: [
            { at: '2026-09-27T11:58:00Z', value: 10 },
            { at: '2026-09-27T11:59:00Z', value: 11 },
            { at: NOW, value: 12 },
          ],
        };
      },
    });
    await renderCard();

    await user.click(await screen.findByRole('button', { name: 'Graph disk /var used_percent' }));

    await waitFor(() => expect(asked).toHaveLength(1));
    expect(asked[0]).toEqual({ check: 'disk', item: '/var', metric: 'used_percent', range: '1h' });
    expect(await screen.findByRole('img', { name: 'disk /var used_percent over the last hour, 3 samples' })).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '7 d' }));

    await waitFor(() => expect(asked).toHaveLength(2));
    expect(asked[1]).toEqual({ check: 'disk', item: '/var', metric: 'used_percent', range: '7d' });
    expect(await screen.findByRole('img', { name: /over the last 7 days, 3 samples/ })).toBeInTheDocument();
  });

  // Backlog 3.15: 30 d and 90 d are offered only where the organization's
  // effective retention reaches that far.
  it.each([
    [7, ['1 h', '24 h', '7 d']],
    [30, ['1 h', '24 h', '7 d', '30 d']],
    [90, ['1 h', '24 h', '7 d', '30 d', '90 d']],
    [365, ['1 h', '24 h', '7 d', '30 d', '90 d']],
  ])('offers the ranges a retention of %i days covers', async (effective, labels) => {
    const user = userEvent.setup();
    const asked: string[] = [];
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/orgs/acme/hosts/h1/checks': THREE_SOURCES,
      'GET /api/v1/orgs/acme/settings/monitoring': {
        settings: { client_absent_days: 14, retention_days: null, retention_max_days: effective, retention_effective_days: effective },
      },
      'GET /api/v1/orgs/acme/hosts/h1/metrics': (req: MockRequest) => {
        asked.push(req.search.get('range') ?? '');
        return { check: 'disk', item: '/var', metric: 'used_percent', range: req.search.get('range'), from: NOW, to: NOW, points: [] };
      },
    });
    await renderCard();

    await user.click(await screen.findByRole('button', { name: 'Graph disk /var used_percent' }));
    await waitFor(() => expect(screen.getByRole('button', { name: '1 h' })).toBeInTheDocument());
    await waitFor(() =>
      expect(
        screen
          .getAllByRole('button', { pressed: undefined })
          .map((b) => b.textContent)
          .filter((x) => /^\d+ [hd]$/.test(x ?? '')),
      ).toEqual(labels),
    );
    if (labels.includes('90 d')) {
      await user.click(screen.getByRole('button', { name: '90 d' }));
      await waitFor(() => expect(asked).toContain('90d'));
    }
  });

  it('omits the item parameter for a whole-host metric', async () => {
    const user = userEvent.setup();
    const asked: Array<Record<string, string>> = [];
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/orgs/acme/hosts/h1/checks': THREE_SOURCES,
      'GET /api/v1/orgs/acme/hosts/h1/metrics': (req: MockRequest) => {
        asked.push(Object.fromEntries(req.search.entries()));
        return { check: 'cpu', item: '', metric: 'usage_percent', range: '1h', from: NOW, to: NOW, points: [] };
      },
    });
    await renderCard();

    await user.click(await screen.findByRole('button', { name: 'Graph cpu usage_percent' }));

    await waitFor(() => expect(asked).toHaveLength(1));
    // "omit for a whole-host metric" — not `item=`, which would be a
    // different query string for the same question.
    expect(asked[0]).toEqual({ check: 'cpu', metric: 'usage_percent', range: '1h' });
    expect(await screen.findByText('No samples in this range.')).toBeInTheDocument();
  });

  it('shows the server’s own message once, without retrying a final answer', async () => {
    const user = userEvent.setup();
    let attempts = 0;
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/orgs/acme/hosts/h1/checks': THREE_SOURCES,
      'GET /api/v1/orgs/acme/hosts/h1/metrics': () => {
        attempts += 1;
        return new Response(JSON.stringify({ detail: 'host has no metric "used_percent" for check "disk"' }), { status: 404 });
      },
    });
    // A client that WOULD retry three times, so the hook's own retry: false
    // is what decides the count. With the suite's usual retry: false client
    // this assertion would hold no matter what the hook asked for.
    await renderCard(true, true, 3);

    await user.click(await screen.findByRole('button', { name: 'Graph disk /var used_percent' }));

    expect(await screen.findByText('host has no metric "used_percent" for check "disk"')).toBeInTheDocument();
    // 404 for an unknown tuple, 400 for a discrete metric or a bad range:
    // every failure this route produces is final, and asking again only
    // delays the message.
    expect(attempts).toBe(1);
  });

  it('shows which window is on screen', async () => {
    const user = userEvent.setup();
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/orgs/acme/hosts/h1/checks': THREE_SOURCES,
      'GET /api/v1/orgs/acme/hosts/h1/metrics': { check: 'cpu', item: '', metric: 'usage_percent', range: '1h', from: NOW, to: NOW, points: [] },
    });
    await renderCard();

    await user.click(await screen.findByRole('button', { name: 'Graph cpu usage_percent' }));

    // Without this the range switch is three identical buttons and an
    // operator has no way to tell which window they are looking at.
    expect(screen.getByRole('button', { name: '1 h', pressed: true })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '24 h', pressed: false })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '7 d', pressed: false })).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '24 h' }));

    expect(screen.getByRole('button', { name: '24 h', pressed: true })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '1 h', pressed: false })).toBeInTheDocument();
  });

  it('shows a viewer the list and an operator the way to change it', async () => {
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/checks': THREE_SOURCES,
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
    });
    const { unmount } = await renderCard(true, false);
    expect(await screen.findByRole('heading', { name: 'cpu' })).toBeInTheDocument();
    expect(screen.queryByRole('link', { name: 'Manage checks' })).not.toBeInTheDocument();
    unmount();

    await renderCard(true, true);
    expect(await screen.findByRole('link', { name: 'Manage checks' })).toBeInTheDocument();
  });

  it('asks for nothing at all without checks.read', async () => {
    const fetch = mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/checks': THREE_SOURCES,
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
    });
    await renderCard(false, true, false, false);

    expect(await screen.findByText(/Monitoring is visible to members/)).toBeInTheDocument();
    expect(fetch).not.toHaveBeenCalled();
  });

  it('reports a failed read in the card instead of an empty monitoring section', async () => {
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/orgs/acme/hosts/h1/checks': () => new Response(JSON.stringify({ detail: 'checks unavailable' }), { status: 500 }),
    });
    await renderCard(true, true, false, false);

    expect(await screen.findByRole('alert')).toHaveTextContent('checks unavailable');
  });

  describe('item decisions (v0.3b-3)', () => {
    /** An ignored value as the server actually sends it for a tuple with
     * no prior history: `state: null`, because nothing has judged it. */
    const ignoredValue = (over: Record<string, unknown> = {}) => ({
      item: '/var',
      metric: 'used_percent',
      value: 81.25,
      at: NOW,
      stale: false,
      state: null,
      flapping: false,
      ignored: true,
      ...over,
    });

    const diskCheck = (values: unknown[]) =>
      check({ definition_id: 'd2', key: 'disk', plugin: 'disk', interval_seconds: 300, source: 'org', values });

    /** A host-scoped exact decision on this very tuple — the one shape
     * the row's own button could have written itself, and therefore the
     * one it must flip with a PUT rather than stack a second POST on. */
    const hostExactIgnore = {
      id: 'hd1',
      scope: 'host',
      host_id: 'h1',
      check_key: 'disk',
      match_kind: 'exact',
      pattern: '/var',
      decision: 'ignore',
      created_at: NOW,
      updated_at: NOW,
    };

    it('renders an ignored row as text — never "not yet evaluated" — even when a stale crit state is still attached', async () => {
      // Review focus: internal/items' own Apply deletes the state row the
      // instant an item is ignored, so the next read is guaranteed to
      // carry state: null — but this fixture goes further and keeps
      // state: 'crit' on the wire, to prove `ignored` wins regardless of
      // whatever the state field happens to say, not only in the one
      // shape the server actually produces.
      mockApi({
        'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
        'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
        'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
        'GET /api/v1/orgs/acme/hosts/h1/checks': {
          host_id: 'h1',
          monitored: true,
          checks: [diskCheck([ignoredValue({ state: 'crit' })])],
        },
      });
      await renderCard();

      expect(await screen.findByText('ignored')).toBeInTheDocument();
      expect(row('disk', '/var used_percent').queryByText('crit')).not.toBeInTheDocument();
      expect(row('disk', '/var used_percent').queryByText('not yet evaluated')).not.toBeInTheDocument();
    });

    // The pre-drop state row survives until the next tick (Apply deletes
    // it when the evaluator next runs), so for those seconds an ignored
    // row still carries state_stale, flapping and a "judged ..." tooltip
    // from before the decision. Rendered, they say "the engine stopped
    // judging this" — which sends an operator hunting a dead ticker
    // instead of recognising the decision they just made.
    it('shows neither "stale verdict" nor "flapping" on an ignored row, nor a judged-at tooltip, while the pre-drop state row is still there', async () => {
      mockApi({
        'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
        'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
        'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
        'GET /api/v1/orgs/acme/hosts/h1/checks': {
          host_id: 'h1',
          monitored: true,
          checks: [
            diskCheck([
              ignoredValue({
                state: 'crit',
                since: '2026-01-01T00:00:00Z',
                evaluated_at: '2026-01-01T00:00:00Z',
                state_stale: true,
                flapping: true,
                decided_by: hostExactIgnore,
              }),
            ]),
          ],
        },
      });
      await renderCard();

      expect(await screen.findByText('ignored')).toBeInTheDocument();
      expect(screen.queryByText('stale verdict')).not.toBeInTheDocument();
      expect(screen.queryByText('flapping')).not.toBeInTheDocument();
      expect(row('disk', '/var used_percent').queryByTitle(/judged/)).not.toBeInTheDocument();
    });

    // The fallback, for an ignored value carrying no decision of its own.
    // The server cannot produce that pairing any more — `ignored` and
    // `decided_by` come out of one items.Decide call on the same value,
    // and a verdict of ignore always has a decision behind it — but a
    // bare, unexplained "ignored" with no affordance to even ask why is
    // the exact confusion ruling 2 is written to prevent, so the
    // disclosure must still appear and must say honestly that the origin
    // is not known rather than guess a scope nobody told this card.
    it('still offers the disclosure for an ignored row whose value names no decision, and says the origin is not known', async () => {
      const user = userEvent.setup();
      mockApi({
        'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
        'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
        'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
        // ignored: true with no decided_by — the shape this fallback is for.
        'GET /api/v1/orgs/acme/hosts/h1/checks': { host_id: 'h1', monitored: true, checks: [diskCheck([ignoredValue()])] },
      });
      await renderCard();

      expect(await screen.findByText('ignored')).toBeInTheDocument();
      const summary = screen.getByText('Why ignored');
      // Closed, not absent — the body text exists in the DOM already (a
      // native <details>) but is not shown until the summary is opened.
      expect(screen.getByText(/Origin not known/)).not.toBeVisible();

      await user.click(summary);

      expect(screen.getByText('Origin not known — the last read of this value named no decision behind it.')).toBeInTheDocument();
      // Never a guess: no scope, pattern or note is invented in its place.
      expect(screen.queryByText(/organization pattern/)).not.toBeInTheDocument();
      expect(screen.queryByText('Set on this host')).not.toBeInTheDocument();
    });

    // Backlog 3.45. A whole-host metric has no item, and this card used
    // to drop both the origin and the disclosure for one — defensible
    // only while the server never reported such a tuple as ignored. It
    // does now: items.Match('*', '') is true, so a host-scoped glob over
    // check_key cpu really does stop cpu.used_percent being judged.
    //
    // The row with the hardest silencing to trace is exactly this one:
    // there is no item underneath it to look up on the Items tab, so the
    // disclosure is the only place the operator can be told. A bare
    // "ignored" with nothing to ask is the confusion the fallback above
    // already exists to prevent.
    it('explains an ignored whole-host metric, which has no item row to look it up on', async () => {
      const user = userEvent.setup();
      mockApi({
        'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
        'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
        'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
        'GET /api/v1/orgs/acme/hosts/h1/checks': {
          host_id: 'h1',
          monitored: true,
          checks: [
            check({
              definition_id: 'd3',
              key: 'cpu',
              plugin: 'cpu',
              interval_seconds: 60,
              source: 'org',
              values: [
                ignoredValue({
                  item: '',
                  decided_by: { id: 'dec-glob', scope: 'host', match_kind: 'glob', pattern: '*', decision: 'ignore' },
                }),
              ],
            }),
          ],
        },
      });
      await renderCard();

      expect(await screen.findByText('ignored')).toBeInTheDocument();
      await user.click(screen.getByText('Why ignored'));
      expect(screen.getByText(/Set on this host/)).toBeInTheDocument();

      // The row ACTION stays item-only: a glob is not something this row
      // can flip, so offering Watch here would promise an edit that the
      // older-created_at tie-break would silently lose.
      expect(screen.queryByRole('button', { name: /Watch|Ignore/ })).not.toBeInTheDocument();
    });

    // Backlog 3.13g: a decision on the plugin key reaches a copied check, and
    // the row says so; one on the row's own key adds no marker.
    it.each([
      ['a plugin-key decision', 'disk', true],
      ['an own-key decision', 'disk-data', false],
    ])('marks the origin "via the plugin’s decision" only for %s', async (_name, decisionKey, marked) => {
      const user = userEvent.setup();
      mockApi({
        'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
        'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
        'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
        'GET /api/v1/orgs/acme/hosts/h1/checks': {
          host_id: 'h1',
          monitored: true,
          checks: [
            check({
              definition_id: 'd2',
              key: 'disk-data',
              plugin: 'disk',
              interval_seconds: 300,
              source: 'org',
              values: [
                ignoredValue({
                  decided_by: { id: 'dec-org', scope: 'org', check_key: decisionKey, match_kind: 'glob', pattern: '*', decision: 'ignore' },
                }),
              ],
            }),
          ],
        },
      });
      await renderCard();

      await user.click(await screen.findByText('Why ignored'));
      expect(screen.getByText(/By the organization pattern/)).toBeInTheDocument();
      if (marked) {
        expect(screen.getByText(/via the plugin’s decision/)).toBeInTheDocument();
      } else {
        expect(screen.queryByText(/via the plugin’s decision/)).not.toBeInTheDocument();
      }
    });

    it('names an organization pattern as the origin, with its note, once the row is opened — not before', async () => {
      const user = userEvent.setup();
      mockApi({
        'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
        'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
        'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
        'GET /api/v1/orgs/acme/hosts/h1/checks': {
          host_id: 'h1',
          monitored: true,
          checks: [
            diskCheck([
              ignoredValue({
                decided_by: {
                  id: 'od1',
                  scope: 'org',
                  check_key: 'disk',
                  match_kind: 'glob',
                  pattern: '/mnt/scratch-*',
                  decision: 'ignore',
                  note: 'Backup volume runs hot on purpose.',
                  created_at: NOW,
                  updated_at: NOW,
                },
              }),
            ]),
          ],
        },
      });
      await renderCard();

      expect(await screen.findByText('ignored')).toBeInTheDocument();
      // Closed, not absent: a native <details>, so the content is already
      // in the DOM for a click handler to reveal with no extra fetch —
      // what "not before" asserts is that it starts unopened.
      expect(screen.getByText(/organization pattern/)).not.toBeVisible();

      await user.click(screen.getByText('Why ignored'));

      expect(
        screen.getByText('By the organization pattern `/mnt/scratch-*` — Backup volume runs hot on purpose.'),
      ).toBeInTheDocument();
    });

    it('names "set on this host" for a decision made here, without repeating the pattern', async () => {
      const user = userEvent.setup();
      mockApi({
        'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
        'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
        'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
        'GET /api/v1/orgs/acme/hosts/h1/checks': {
          host_id: 'h1',
          monitored: true,
          checks: [
            diskCheck([
              ignoredValue({
                decided_by: {
                  id: 'hd1',
                  scope: 'host',
                  host_id: 'h1',
                  check_key: 'disk',
                  match_kind: 'exact',
                  pattern: '/var',
                  decision: 'ignore',
                  created_at: NOW,
                  updated_at: NOW,
                },
              }),
            ]),
          ],
        },
      });
      await renderCard();

      await user.click(await screen.findByText('Why ignored'));

      expect(screen.getByText('Set on this host')).toBeInTheDocument();
      expect(screen.queryByText(/organization pattern/)).not.toBeInTheDocument();
    });

    // Review focus 3: an organization pattern would ignore this item, but a
    // host-scoped exact watch overrules it. The row must show the ordinary
    // verdict (not "ignored") AND name the host decision as the one that
    // decided it — a resolver that silently ignored the org pattern
    // altogether would ALSO show the right verdict, so the verdict alone
    // proves nothing; only the disclosure naming the host decision does.
    it('shows a host watch overruling an organization pattern, and names the host decision as the one that decided it', async () => {
      const user = userEvent.setup();
      mockApi({
        'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
        'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
        'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
        'GET /api/v1/orgs/acme/hosts/h1/checks': {
          host_id: 'h1',
          monitored: true,
          checks: [
            diskCheck([
              {
                item: '/var',
                metric: 'used_percent',
                value: 81.25,
                at: NOW,
                stale: false,
                state: 'ok',
                flapping: false,
                ignored: false,
                decided_by: {
                  id: 'hd1',
                  scope: 'host',
                  host_id: 'h1',
                  check_key: 'disk',
                  match_kind: 'exact',
                  pattern: '/var',
                  decision: 'watch',
                  note: 'Needs eyes on it despite the fleet-wide pattern.',
                  created_at: NOW,
                  updated_at: NOW,
                },
              },
            ]),
          ],
        },
      });
      await renderCard();

      expect((await screen.findAllByText('ok')).length).toBeGreaterThan(0);
      expect(screen.queryByText('ignored')).not.toBeInTheDocument();

      await user.click(screen.getByText('Why watched'));

      expect(
        screen.getByText('Set on this host — Needs eyes on it despite the fleet-wide pattern.'),
      ).toBeInTheDocument();
    });

    it('offers the row action to ignore an item, and posts a host-scoped exact decision for it', async () => {
      const user = userEvent.setup();
      let posted: unknown;
      mockApi({
        'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
        'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
        'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
        'GET /api/v1/orgs/acme/hosts/h1/checks': THREE_SOURCES,
        'POST /api/v1/orgs/acme/item-decisions': (req: MockRequest) => {
          posted = req.body;
          return { decision: { id: 'new', ...(req.body as object), created_at: NOW, updated_at: NOW } };
        },
      });
      await renderCard();

      await user.click(await screen.findByRole('button', { name: 'Ignore disk /var' }));

      expect(posted).toEqual({
        scope: 'host',
        host_id: 'h1',
        check_key: 'disk',
        match_kind: 'exact',
        pattern: '/var',
        decision: 'ignore',
      });
    });

    // The bug this pins: the row used to learn WHICH decision governs it
    // from GET /hosts/{id}/items — a second, independently-timed read of
    // check_items, which the evaluation ticker only fills on its next
    // pass. This fixture is that window, and nothing else: the value is
    // ignored and names the host-scoped exact decision that did it,
    // while the items route still knows nothing about the tuple. The
    // button must PUT that decision. A POST would be a second host-exact
    // decision on the same tuple, and items' tie-break at equal
    // specificity is the OLDER created_at — so the new one would lose,
    // the row would not move, no error would appear, and every further
    // click would add another dead row.
    it('flips a decision the value itself names with a PUT, even when the items route knows nothing about the tuple yet', async () => {
      const user = userEvent.setup();
      let put: unknown;
      let posted = false;
      mockApi({
        // Empty on purpose: discovery has not run for this item yet.
        'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
        'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
        'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
        'GET /api/v1/orgs/acme/hosts/h1/checks': {
          host_id: 'h1',
          monitored: true,
          checks: [diskCheck([ignoredValue({ decided_by: hostExactIgnore })])],
        },
        'PUT /api/v1/orgs/acme/item-decisions/hd1': (req: MockRequest) => {
          put = req.body;
          return { decision: { ...hostExactIgnore, ...(req.body as object) } };
        },
        'POST /api/v1/orgs/acme/item-decisions': () => {
          posted = true;
          return new Response(JSON.stringify({ detail: 'a second decision would lose the tie-break' }), { status: 500 });
        },
      });
      await renderCard();

      await user.click(await screen.findByRole('button', { name: 'Watch disk /var' }));

      expect(posted).toBe(false);
      expect(put).toEqual({
        scope: 'host',
        host_id: 'h1',
        check_key: 'disk',
        match_kind: 'exact',
        pattern: '/var',
        decision: 'watch',
      });
    });

    it('offers no item decision action for a whole-host metric — an item with no name is not a thing to ignore', async () => {
      mockApi({
        'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
        'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
        'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
        'GET /api/v1/orgs/acme/hosts/h1/checks': THREE_SOURCES,
      });
      await renderCard();

      await screen.findByRole('heading', { name: 'cpu' });
      expect(screen.queryByRole('button', { name: /Ignore cpu/ })).not.toBeInTheDocument();
      expect(screen.queryByRole('button', { name: /Watch cpu/ })).not.toBeInTheDocument();
    });

    it('hides the row action from a viewer, but still shows the ignored marker and its origin', async () => {
      mockApi({
        'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
        'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
        'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
        'GET /api/v1/orgs/acme/hosts/h1/checks': {
          host_id: 'h1',
          monitored: true,
          checks: [diskCheck([ignoredValue({ decided_by: hostExactIgnore })])],
        },
      });
      await renderCard(true, false);

      expect(await screen.findByText('ignored')).toBeInTheDocument();
      expect(screen.getByText('Why ignored')).toBeInTheDocument();
      expect(screen.queryByRole('button', { name: /Watch disk/ })).not.toBeInTheDocument();
      expect(screen.queryByRole('button', { name: /Ignore disk/ })).not.toBeInTheDocument();
    });
  });
});

describe('HostChecksCard — plugin descriptors', () => {
  it('still renders the values when the descriptors cannot be read, judging graphs by the reading alone', async () => {
    mockApi({
      'GET /api/v1/orgs/acme/hosts/h1/checks': THREE_SOURCES,
      'GET /api/v1/orgs/acme/hosts/h1/items': { items: [] },
      'GET /api/v1/orgs/acme/hosts/h1/effective-rules': { effective: [] },
      'GET /api/v1/orgs/acme/monitoring-groups': { groups: [] },
      'GET /api/v1/check-plugins': () => new Response(JSON.stringify({ detail: 'boom' }), { status: 500 }),
    });
    await renderCard();

    expect(await screen.findByRole('button', { name: 'Graph cpu usage_percent' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Graph nginx/ })).not.toBeInTheDocument();
  });
});
