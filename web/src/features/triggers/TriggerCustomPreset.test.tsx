import { describe, expect, it } from 'vitest';
import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ToastProvider } from '../../ui/toast.tsx';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { pickOption } from '../../test/pickOption.ts';
import { TriggersDialog } from './TriggersDialog.tsx';
import { ConfirmProvider } from '../../ui/confirm.tsx';

// The custom sender preset (backlog 2.151): its auth, signature header and
// prefix show only for it, the replay header only for pulsix and custom
// with HMAC, and the card names the whole arrangement.
const hub = (over: Record<string, unknown> = {}) => ({
  id: 'tr1', kind: 'template_run', template_id: 't1', name: 'hub ssh access', enabled: true, preset: 'custom', auth: 'hmac',
  signature_header: 'X-Hub-Signature-256', signature_prefix: 'sha256=', timestamp_header: 'X-Hub-Timestamp', allow_cidrs: [],
  mapping: { extra_vars: {} }, on_active: 'queue', rate_limit: { count: 10, per: '1m' }, url: 'https://pulsix.example.test/api/v1/hooks/jobs/tr1',
  revision: 3, created_at: '', updated_at: '', ...over,
});

function renderDialog() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ConfirmProvider>
        <ToastProvider>
          <TriggersDialog org="acme" target={{ kind: 'template_run', id: 't1', name: 'patch-all' }} canWrite canRun onClose={() => {}} />
        </ToastProvider>
      </ConfirmProvider>
    </QueryClientProvider>,
  );
}

describe('custom trigger preset', () => {
  it('shows the custom fields only for custom and the replay header only with HMAC', async () => {
    const user = userEvent.setup();
    mockApi({ 'GET /api/v1/orgs/acme/triggers': { triggers: [] } });
    renderDialog();
    await user.click(await screen.findByRole('button', { name: 'New trigger' }));
    // pulsix (the default): replay header, no custom fields.
    expect(screen.getByLabelText('Replay protection header')).toBeInTheDocument();
    expect(screen.queryByLabelText('Signature header')).not.toBeInTheDocument();
    await pickOption(screen, 'Sender', { value: 'github' });
    expect(screen.queryByLabelText('Replay protection header')).not.toBeInTheDocument();
    expect(screen.queryByLabelText('Signature header')).not.toBeInTheDocument();
    await pickOption(screen, 'Sender', { value: 'custom' });
    expect(screen.getByLabelText('Signature header')).toBeInTheDocument();
    expect(screen.getByLabelText('Signature prefix')).toBeInTheDocument();
    expect(screen.getByLabelText('Replay protection header')).toBeInTheDocument();
    await pickOption(screen, 'Authentication', { value: 'token' });
    expect(screen.queryByLabelText('Replay protection header')).not.toBeInTheDocument();
  });

  it('creates the hub trigger with its custom settings', async () => {
    const user = userEvent.setup();
    let posted: unknown;
    mockApi({
      'GET /api/v1/orgs/acme/triggers': { triggers: [] },
      'GET /api/v1/orgs/acme/triggers/tr1/deliveries': { deliveries: [] },
      'POST /api/v1/orgs/acme/triggers': (req: MockRequest) => {
        posted = req.body;
        return { trigger: hub(), secret: 'whsec-once', url: hub().url };
      },
    });
    renderDialog();
    await user.click(await screen.findByRole('button', { name: 'New trigger' }));
    await user.type(screen.getByLabelText('Name'), 'hub ssh access');
    await pickOption(screen, 'Sender', { value: 'custom' });
    await user.type(screen.getByLabelText('Signature header'), 'X-Hub-Signature-256');
    await user.type(screen.getByLabelText('Signature prefix'), 'sha256=');
    await user.type(screen.getByLabelText('Replay protection header'), 'X-Hub-Timestamp');
    await user.click(screen.getByRole('button', { name: 'Create trigger' }));
    expect(await screen.findByText('whsec-once')).toBeInTheDocument();
    expect(posted).toMatchObject({
      preset: 'custom', auth: 'hmac', signature_header: 'X-Hub-Signature-256', signature_prefix: 'sha256=', timestamp_header: 'X-Hub-Timestamp',
    });
  });

  it('sends no custom settings and no replay header for a fixed preset', async () => {
    const user = userEvent.setup();
    let posted: Record<string, unknown> = {};
    mockApi({
      'GET /api/v1/orgs/acme/triggers': { triggers: [] },
      'GET /api/v1/orgs/acme/triggers/tr1/deliveries': { deliveries: [] },
      'POST /api/v1/orgs/acme/triggers': (req: MockRequest) => {
        posted = req.body as Record<string, unknown>;
        return { trigger: hub({ preset: 'github' }), secret: 's', url: hub().url };
      },
    });
    renderDialog();
    await user.click(await screen.findByRole('button', { name: 'New trigger' }));
    await user.type(screen.getByLabelText('Name'), 'gh');
    await pickOption(screen, 'Sender', { value: 'custom' });
    await user.type(screen.getByLabelText('Signature header'), 'X-Sig');
    await user.type(screen.getByLabelText('Replay protection header'), 'X-Ts');
    await pickOption(screen, 'Sender', { value: 'github' });
    await user.click(screen.getByRole('button', { name: 'Create trigger' }));
    await screen.findByText('s');
    expect(posted.preset).toBe('github');
    for (const key of ['auth', 'signature_header', 'signature_prefix', 'timestamp_header']) expect(posted).not.toHaveProperty(key);
  });

  it('shows the arrangement on the card and edits a custom trigger', async () => {
    const user = userEvent.setup();
    let put: unknown;
    mockApi({
      'GET /api/v1/orgs/acme/triggers': { triggers: [hub()] },
      'GET /api/v1/orgs/acme/triggers/tr1/deliveries': { deliveries: [] },
      'PUT /api/v1/orgs/acme/triggers/tr1': (req: MockRequest) => {
        put = req.body;
        return { trigger: hub({ revision: 4 }) };
      },
    });
    renderDialog();
    const dialog = await screen.findByRole('dialog', { name: 'Triggers · patch-all' });
    expect(await within(dialog).findByText('Auth: Custom · HMAC signature · X-Hub-Signature-256 · prefix "sha256="')).toBeInTheDocument();
    expect(within(dialog).getByText(/X-Hub-Signature-256: sha256=\$sig/)).toBeInTheDocument();
    await user.click(within(dialog).getByRole('button', { name: 'Edit' }));
    expect(screen.getByLabelText('Signature header')).toHaveValue('X-Hub-Signature-256');
    expect(screen.getByLabelText('Signature prefix')).toHaveValue('sha256=');
    expect(screen.getByLabelText('Replay protection header')).toHaveValue('X-Hub-Timestamp');
    await user.clear(screen.getByLabelText('Signature prefix'));
    await user.click(screen.getByRole('button', { name: 'Save' }));
    await screen.findByText(/Auth: Custom/);
    expect(put).toMatchObject({ preset: 'custom', auth: 'hmac', signature_header: 'X-Hub-Signature-256', timestamp_header: 'X-Hub-Timestamp' });
    expect(put).not.toHaveProperty('signature_prefix');
  });
});
