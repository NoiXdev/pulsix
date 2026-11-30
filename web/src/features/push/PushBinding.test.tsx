import { afterEach, describe, expect, it, vi } from 'vitest';
import { waitFor } from '@testing-library/react';
import { mockApi, type MockRequest } from '../../test/mockApi.ts';
import { renderRoutes } from '../../test/renderRoutes.tsx';
import { PushBinding } from './PushBinding.tsx';

function fakeBrowser(subscribed: boolean) {
  const sub = {
    endpoint: 'https://fcm.googleapis.com/fcm/send/here',
    getKey: (name: string) => new TextEncoder().encode(name).buffer,
  };
  const reg = { pushManager: { getSubscription: vi.fn(async () => (subscribed ? sub : null)) } };
  Object.defineProperty(navigator, 'serviceWorker', { value: { getRegistration: vi.fn(async () => reg) }, configurable: true });
  vi.stubGlobal('PushManager', function PushManager() {});
  vi.stubGlobal('Notification', Object.assign(function Notification() {}, { permission: 'granted' }));
  vi.stubGlobal('isSecureContext', true);
}

afterEach(() => {
  vi.unstubAllGlobals();
  Reflect.deleteProperty(navigator, 'serviceWorker');
});

function setup(enabled: boolean) {
  const calls: string[] = [];
  const confirmed: unknown[] = [];
  mockApi({
    'GET /api/v1/auth/me/push': (req: MockRequest) => {
      calls.push(`${req.method} ${req.path}`);
      return { enabled, unreachable: false, browsers: [] };
    },
    'POST /api/v1/auth/me/push/browsers/confirm': (req: MockRequest) => {
      confirmed.push(req.body);
      return { enabled, unreachable: false, browsers: [] };
    },
  });
  renderRoutes([{ path: '/hosts', component: PushBinding }], '/o/acme/hosts');
  return { calls, confirmed };
}

describe('PushBinding', () => {
  it('confirms the browser subscription with its keys while push is on', async () => {
    fakeBrowser(true);
    const { confirmed } = setup(true);
    await waitFor(() =>
      expect(confirmed).toEqual([{ endpoint: 'https://fcm.googleapis.com/fcm/send/here', p256dh: 'cDI1NmRo', auth: 'YXV0aA' }]),
    );
  });

  it('sends nothing while push is off (fix round 1, F11)', async () => {
    fakeBrowser(true);
    const { calls, confirmed } = setup(false);
    await waitFor(() => expect(calls).toEqual(['GET /api/v1/auth/me/push']));
    await new Promise((r) => setTimeout(r, 20));
    expect(confirmed).toEqual([]);
  });

  it('asks nothing when the browser holds no subscription', async () => {
    fakeBrowser(false);
    const { calls } = setup(true);
    await new Promise((r) => setTimeout(r, 20));
    expect(calls).toEqual([]);
  });
});
