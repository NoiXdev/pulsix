import { afterEach, describe, expect, it, vi } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { renderRoutes } from '../../test/renderRoutes.tsx';
import { PushCard } from './PushCard.tsx';

const KEY = 'BP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8';

const status = (over: Record<string, unknown> = {}) => ({
  enabled: true,
  public_key: KEY,
  unreachable: false,
  browsers: [
    { id: 'b-1', browser: 'Firefox', system: 'Linux', created_at: '2026-11-30T10:00:00Z', last_delivered_at: '2026-11-30T11:00:00Z', this_session: true },
    { id: 'b-2', browser: '', system: '', created_at: '2026-11-29T10:00:00Z', this_session: false },
  ],
  ...over,
});

/** fakeBrowser installs a browser with push that already holds a
 * subscription when subscribed is set. */
function fakeBrowser(subscribed: boolean) {
  const subscription = {
    endpoint: 'https://push.example.test/here',
    options: { applicationServerKey: null },
    getKey: (name: string) => new TextEncoder().encode(name).buffer,
    unsubscribe: vi.fn(async () => true),
  };
  const pushManager = {
    getSubscription: vi.fn(async () => (subscribed ? subscription : null)),
    subscribe: vi.fn(async () => subscription),
  };
  const reg = { active: {}, pushManager };
  Object.defineProperty(navigator, 'serviceWorker', {
    value: { register: vi.fn(async () => reg), getRegistration: vi.fn(async () => reg) },
    configurable: true,
  });
  vi.stubGlobal('PushManager', function PushManager() {});
  vi.stubGlobal('Notification', Object.assign(function Notification() {}, { permission: 'default', requestPermission: vi.fn(async () => 'granted') }));
  vi.stubGlobal('isSecureContext', true);
  return subscription;
}

afterEach(() => {
  vi.unstubAllGlobals();
  Reflect.deleteProperty(navigator, 'serviceWorker');
});

function setup(doc: unknown, extra: Record<string, unknown> = {}) {
  const calls: { method: string; path: string; body: unknown }[] = [];
  const record = (answer: unknown) => (req: MockRequest) => {
    calls.push({ method: req.method, path: req.path, body: req.body });
    return answer;
  };
  mockApi({
    'GET /api/v1/auth/me/push': doc,
    'POST /api/v1/auth/me/push/browsers/confirm': record(doc),
    'POST /api/v1/auth/me/push/browsers': record(doc),
    'DELETE /api/v1/auth/me/push/browsers/b-2': record(status({ browsers: [] })),
    'POST /api/v1/auth/me/push/test': record({ delivered: 2, removed: 0, failed: 0, unreachable: false }),
    ...extra,
  });
  renderRoutes([{ path: '/notifications', component: PushCard }], '/o/acme/notifications');
  return calls;
}

describe('PushCard', () => {
  it('is not shown while push is off on the installation', async () => {
    fakeBrowser(false);
    setup({ enabled: false, unreachable: false, browsers: [] });
    await waitFor(() => expect(screen.queryByText('Browser notifications')).toBeNull());
  });

  it('lists the browsers, marks this one, and binds it to the session', async () => {
    fakeBrowser(true);
    const calls = setup(status());
    expect(await screen.findByText('Firefox on Linux')).toBeInTheDocument();
    expect(screen.getByText('This browser')).toBeInTheDocument();
    expect(screen.getByText('Unknown browser')).toBeInTheDocument();
    expect(screen.getByText(/nothing delivered yet/)).toBeInTheDocument();
    expect(await screen.findByText('On for this browser')).toBeInTheDocument();
    expect(screen.getByText(/need HTTPS/)).toBeInTheDocument();
    await waitFor(() =>
      expect(calls).toContainEqual({
        method: 'POST',
        path: '/api/v1/auth/me/push/browsers/confirm',
        body: { endpoint: 'https://push.example.test/here', p256dh: 'cDI1NmRo', auth: 'YXV0aA' },
      }),
    );
  });

  it('turns push on for this browser', async () => {
    const user = userEvent.setup();
    fakeBrowser(false);
    const calls = setup(status({ browsers: [] }));
    await user.click(await screen.findByRole('button', { name: 'Turn on for this browser' }));
    await waitFor(() =>
      expect(calls).toContainEqual({
        method: 'POST',
        path: '/api/v1/auth/me/push/browsers',
        body: { endpoint: 'https://push.example.test/here', p256dh: 'cDI1NmRo', auth: 'YXV0aA' },
      }),
    );
  });

  it('subscribes afresh when the server holds the endpoint with other keys (409)', async () => {
    const user = userEvent.setup();
    const first = fakeBrowser(false);
    let n = 0;
    const fresh = { ...first, endpoint: 'https://push.example.test/fresh', unsubscribe: vi.fn(async () => true) };
    first.unsubscribe.mockImplementation(async () => {
      n++;
      return true;
    });
    // After the old subscription is dropped, the browser hands out a new one.
    const reg = await navigator.serviceWorker.getRegistration('/push-worker/');
    const pm = (reg as unknown as { pushManager: { getSubscription: ReturnType<typeof vi.fn>; subscribe: ReturnType<typeof vi.fn> } }).pushManager;
    pm.getSubscription.mockImplementation(async () => (n === 0 ? first : null));
    pm.subscribe.mockImplementation(async () => (n === 0 ? first : fresh));
    const posted: unknown[] = [];
    setup(status({ browsers: [] }), {
      'POST /api/v1/auth/me/push/browsers': (req: MockRequest) => {
        posted.push(req.body);
        if (posted.length === 1) {
          return new Response(JSON.stringify({ detail: 'the browser\'s keys do not match its subscription' }), {
            status: 409,
            headers: { 'Content-Type': 'application/json' },
          });
        }
        return status();
      },
    });
    await user.click(await screen.findByRole('button', { name: 'Turn on for this browser' }));
    await waitFor(() => expect(posted).toHaveLength(2));
    expect(first.unsubscribe).toHaveBeenCalled();
    expect((posted[1] as { endpoint: string }).endpoint).toBe('https://push.example.test/fresh');
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('removes a browser', async () => {
    const user = userEvent.setup();
    fakeBrowser(true);
    const calls = setup(status());
    await user.click(await screen.findByRole('button', { name: 'Remove Unknown browser' }));
    await waitFor(() => expect(calls.some((c) => c.method === 'DELETE' && c.path === '/api/v1/auth/me/push/browsers/b-2')).toBe(true));
  });

  it('sends a test notification', async () => {
    const user = userEvent.setup();
    fakeBrowser(true);
    setup(status());
    await user.click(await screen.findByRole('button', { name: 'Send a test notification' }));
    expect(await screen.findByText('Test notification sent to 2 browsers')).toBeInTheDocument();
  });

  it('says when the push services cannot be reached and when the phone needs the home screen', async () => {
    fakeBrowser(false);
    vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue('Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X)');
    setup(status({ unreachable: true, browsers: [] }));
    expect(await screen.findByRole('alert')).toHaveTextContent('This server cannot reach the browsers’ push services');
    expect(screen.getByRole('note')).toHaveTextContent(/only when Pulsix is added to the home screen/);
    expect(screen.getByRole('button', { name: 'Turn on for this browser' })).toBeDisabled();
    vi.restoreAllMocks();
  });
});
