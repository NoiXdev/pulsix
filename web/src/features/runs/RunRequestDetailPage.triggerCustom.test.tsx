import { describe, expect, it } from 'vitest';
import { QueryClient } from '@tanstack/react-query';
import { screen, within } from '@testing-library/react';
import { mockApi } from '../../test/mockApi.ts';
import { renderRoutes } from '../../test/renderRoutes.tsx';
import { RunRequestDetailPage } from './RunRequestDetailPage.tsx';
import { MEMBERS, RQ, detail, orgAs } from './runRequestTestKit.ts';

const TRIG = '0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a78';
const URL = `https://px.example.test/api/v1/hooks/jobs/${TRIG}`;

const hub = {
  kind: 'template_run',
  template_id: 'tpl1',
  template_name: 'deploy-nginx',
  name: 'hub ssh access',
  enabled: true,
  preset: 'custom',
  auth: 'hmac',
  signature_header: 'X-Hub-Signature-256',
  signature_prefix: 'sha256=',
  timestamp_header: 'X-Hub-Timestamp',
  allow_cidrs: [],
  mapping: {},
  on_active: 'queue',
  rate_limit: { count: 10, per: '1m' },
};

// A request for a custom preset trigger (backlog 2.151) shows how it
// authenticates, the header, the prefix and the replay header, so the
// approver sees exactly what the trigger will accept.
describe('RunRequestDetailPage custom trigger request', () => {
  it('shows the custom arrangement in the sender row', async () => {
    const d = detail({ request: { kind: 'trigger', target_id: TRIG } });
    mockApi({
      'GET /api/v1/orgs/acme': orgAs('operator'),
      'GET /api/v1/orgs/acme/members': MEMBERS,
      [`GET /api/v1/orgs/acme/run-requests/${RQ}`]: {
        ...d,
        picture: {
          template_id: 'tpl1', template_name: 'deploy-nginx', template_revision: 7, limit: '', playbook: { id: '', source: '' }, targets: [],
          vault_identities: [], extra_vars: {}, vars_digest: '', trigger: { action: 'create', trigger_id: TRIG, url: URL, new: hub },
        },
      },
    });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderRoutes([{ path: '/runs/requests/$id', component: RunRequestDetailPage }], `/o/acme/runs/requests/${RQ}`, client);
    const section = await screen.findByRole('region', { name: 'Webhook trigger' });
    const table = within(section).getByRole('table');
    const sender = within(table).getByRole('row', { name: /Sender/ });
    expect(within(sender).getByText('Custom · HMAC signature · X-Hub-Signature-256 · prefix "sha256="')).toBeInTheDocument();
    const replay = within(table).getByRole('row', { name: /Replay protection header/ });
    expect(within(replay).getByText('X-Hub-Timestamp')).toBeInTheDocument();
  });
});
