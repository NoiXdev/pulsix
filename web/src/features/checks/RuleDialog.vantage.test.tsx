import { describe, expect, it } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { pickOption } from '../../test/pickOption.ts';
import { RuleDialog } from './RuleDialog.tsx';
import { ConfirmProvider } from '../../ui/confirm.tsx';
import type { Rule, RuleMetric } from '../../api/types.ts';

// Backlog 3.77: a rule on single probing points.
const METRICS: RuleMetric[] = [
  { name: 'http.response_ms', check_key: 'http', kind: 'numeric', per_vantage: true },
  { name: 'cpu.used_pct', check_key: 'cpu', kind: 'numeric', per_vantage: false },
];

function renderDialog(rule?: Rule, metrics: RuleMetric[] = METRICS) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ConfirmProvider>
        <RuleDialog org="acme" metrics={metrics} groups={[]} onClose={() => {}} rule={rule} />
      </ConfirmProvider>
    </QueryClientProvider>,
  );
}

const SWITCH = 'Judge each probing point separately';

// The organization's agents: two that probe, one opted out (3.82).
const AGENTS = [
  { host_id: 'h9', host_name: 'probe-fra', probes_supported: true },
  { host_id: 'h7', host_name: 'probe-ams', probes_supported: true },
  { host_id: 'h3', host_name: 'laptop-1', probes_supported: false },
];

describe('RuleDialog per probing point', () => {
  it('sends per_vantage with the chosen agent, and nothing for a combined rule', async () => {
    const user = userEvent.setup();
    let posted: Record<string, unknown> = {};
    mockApi({
      'GET /api/v1/orgs/acme/agents': { agents: AGENTS },
      'POST /api/v1/orgs/acme/rules': (req: MockRequest) => ((posted = req.body as Record<string, unknown>), { rule: { id: 'n' } }),
    });
    renderDialog();

    await user.type(screen.getByLabelText('Name'), 'Slow from Frankfurt');
    await user.type(screen.getByLabelText('Value'), '500');
    await user.click(screen.getByLabelText(SWITCH));
    expect(screen.getByText(/opens its own alert/)).toBeInTheDocument();
    await pickOption(screen, 'Probing point', { value: 'agent' });
    await pickOption(screen, 'Probing agent', { value: 'h9' });
    await user.click(screen.getByRole('button', { name: 'Save' }));

    await waitFor(() => expect(posted.per_vantage).toBe(true));
    expect(posted.vantage).toBe('h9');
  });

  it('offers the switch only for a metric probed from several places, and drops it on a switch to another', async () => {
    const user = userEvent.setup();
    let posted: Record<string, unknown> = {};
    mockApi({ 'POST /api/v1/orgs/acme/rules': (req: MockRequest) => ((posted = req.body as Record<string, unknown>), { rule: { id: 'n' } }) });
    renderDialog();

    await user.click(screen.getByLabelText(SWITCH));
    await pickOption(screen, 'Metric', { value: 'cpu.used_pct' });
    expect(screen.queryByLabelText(SWITCH)).not.toBeInTheDocument();
    await user.type(screen.getByLabelText('Name'), 'High CPU');
    await user.type(screen.getByLabelText('Value'), '90');
    await user.click(screen.getByRole('button', { name: 'Save' }));

    await waitFor(() => expect(posted.metric).toBe('cpu.used_pct'));
    expect(posted).not.toHaveProperty('per_vantage');
    expect(posted).not.toHaveProperty('vantage');
  });

  it('reads an edited rule for the Pulsix server back and keeps it', async () => {
    const user = userEvent.setup();
    let put: Record<string, unknown> = {};
    mockApi({ 'PUT /api/v1/orgs/acme/rules/r1': (req: MockRequest) => ((put = req.body as Record<string, unknown>), { rule: { id: 'r1' } }) });
    renderDialog({
      id: 'r1', name: 'Slow from the server', enabled: true, origin: 'user', scope: 'org', per_vantage: true, vantage: 'manager',
      check_key: 'http', metric: 'http.response_ms', severity: 'warn', mode: 'form',
      form: { metric: 'http.response_ms', op: '>', value: 500 }, source: 'http.response_ms > 500',
      for_seconds: 0, created_at: '', updated_at: '',
    });

    expect(screen.getByLabelText(SWITCH)).toBeChecked();
    await user.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(put.per_vantage).toBe(true));
    expect(put.vantage).toBe('manager');
  });

  // Fix round 1, finding 3: an edit saved while the metric catalogue is
  // still loading (or failed) must not turn the rule into a combined one.
  it('keeps a per-vantage rule per vantage while the metric catalogue is unknown', async () => {
    const user = userEvent.setup();
    let put: Record<string, unknown> = {};
    mockApi({ 'PUT /api/v1/orgs/acme/rules/r2': (req: MockRequest) => ((put = req.body as Record<string, unknown>), { rule: { id: 'r2' } }) });
    renderDialog(
      {
        id: 'r2', name: 'Slow from an agent', enabled: true, origin: 'user', scope: 'org', per_vantage: true, vantage: 'h9', vantage_name: 'probe-fra',
        check_key: 'http', metric: 'http.response_ms', severity: 'warn', mode: 'form',
        form: { metric: 'http.response_ms', op: '>', value: 500 }, source: 'http.response_ms > 500',
        for_seconds: 0, created_at: '', updated_at: '',
      },
      [],
    );

    expect(screen.getByLabelText(SWITCH)).toBeChecked();
    await user.clear(screen.getByLabelText('Name'));
    await user.type(screen.getByLabelText('Name'), 'Slow from Frankfurt');
    await user.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(put.name).toBe('Slow from Frankfurt'));
    expect(put.per_vantage).toBe(true);
    expect(put.vantage).toBe('h9');
  });

  // Backlog 3.140: a per-vantage rule may use time windows, which read the
  // probing point's own history; the dialog neither refuses nor drops them.
  it('saves a windowed expression on a per-vantage rule', async () => {
    const user = userEvent.setup();
    let put: Record<string, unknown> = {};
    let validated: Record<string, unknown> = {};
    mockApi({
      'POST /api/v1/orgs/acme/rules/validate': (req: MockRequest) => (
        (validated = req.body as Record<string, unknown>), { ok: true, form_ready: false, source: 'avg(http.response_ms, 5m) > 500' }
      ),
      'PUT /api/v1/orgs/acme/rules/r3': (req: MockRequest) => ((put = req.body as Record<string, unknown>), { rule: { id: 'r3' } }),
    });
    renderDialog({
      id: 'r3', name: 'Slow on average', enabled: true, origin: 'user', scope: 'org', per_vantage: true,
      check_key: 'http', metric: 'http.response_ms', severity: 'warn', mode: 'expression',
      expression: 'avg(http.response_ms, 5m) > 500', source: 'avg(http.response_ms, 5m) > 500',
      for_seconds: 0, created_at: '', updated_at: '',
    });

    expect(screen.getByText(/own history/)).toBeInTheDocument();
    expect(screen.queryByText(/not available/)).not.toBeInTheDocument();
    await waitFor(() => expect(screen.getByRole('button', { name: 'Save' })).not.toBeDisabled());
    expect(validated.per_vantage).toBe(true);
    await user.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(put.per_vantage).toBe(true));
    expect(put.expression).toBe('avg(http.response_ms, 5m) > 500');
  });

  // Fix round 1, finding 7: only agents that can probe are offered.
  it('offers only the agents that probe other hosts', async () => {
    const user = userEvent.setup();
    mockApi({ 'GET /api/v1/orgs/acme/agents': { agents: AGENTS } });
    renderDialog();

    await user.click(screen.getByLabelText(SWITCH));
    await pickOption(screen, 'Probing point', { value: 'agent' });
    await user.click(await screen.findByLabelText('Probing agent'));
    await waitFor(() =>
      expect(
        screen
          .getAllByRole('option')
          .filter((o) => o.getAttribute('data-value'))
          .map((o) => o.textContent),
      ).toEqual(['probe-ams', 'probe-fra']),
    );
  });
});
