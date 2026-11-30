import { afterEach, describe, expect, it, vi } from 'vitest';
import * as browser from './pushBrowser.ts';

const KEY = 'BP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8';

function bytes(s: string): ArrayBuffer {
  return new TextEncoder().encode(s).buffer as ArrayBuffer;
}

/** fakeBrowser installs a browser with service workers and push. */
function fakeBrowser(opts: { permission?: NotificationPermission; ask?: NotificationPermission; existing?: boolean } = {}) {
  const subscription = {
    endpoint: 'https://push.example.test/abc',
    options: { applicationServerKey: null as ArrayBuffer | null },
    getKey: (name: string) => bytes(name === 'auth' ? 'auth-secret-16by' : 'p256dh'),
    unsubscribe: vi.fn(async () => true),
  };
  const pushManager = {
    getSubscription: vi.fn(async () => (opts.existing ? subscription : null)),
    subscribe: vi.fn(async (o: { applicationServerKey: Uint8Array; userVisibleOnly?: boolean }) => {
      subscription.options.applicationServerKey = o.applicationServerKey.buffer as ArrayBuffer;
      return subscription;
    }),
  };
  const reg = { active: {}, pushManager };
  const serviceWorker = {
    register: vi.fn(async () => reg),
    getRegistration: vi.fn(async () => reg),
  };
  Object.defineProperty(navigator, 'serviceWorker', { value: serviceWorker, configurable: true });
  vi.stubGlobal('PushManager', function PushManager() {});
  const requestPermission = vi.fn(async () => opts.ask ?? 'granted');
  vi.stubGlobal('Notification', Object.assign(function Notification() {}, { permission: opts.permission ?? 'default', requestPermission }));
  vi.stubGlobal('isSecureContext', true);
  return { serviceWorker, pushManager, subscription, requestPermission };
}

afterEach(() => {
  vi.unstubAllGlobals();
  Reflect.deleteProperty(navigator, 'serviceWorker');
});

describe('pushBrowser', () => {
  it('registers the worker with a scope no page uses, and subscribes with the installation key', async () => {
    const b = fakeBrowser();
    const sub = await browser.subscribe(KEY);
    expect(b.serviceWorker.register).toHaveBeenCalledWith('/push-worker.js', { scope: '/push-worker/' });
    expect(b.requestPermission).toHaveBeenCalled();
    const call = b.pushManager.subscribe.mock.calls[0][0];
    expect(call.userVisibleOnly).toBe(true);
    expect(call.applicationServerKey).toHaveLength(65);
    expect(sub).toEqual({ endpoint: 'https://push.example.test/abc', p256dh: 'cDI1NmRo', auth: 'YXV0aC1zZWNyZXQtMTZieQ' });
  });

  it('answers null when the person does not allow notifications', async () => {
    const b = fakeBrowser({ ask: 'denied' });
    expect(await browser.subscribe(KEY)).toBeNull();
    expect(b.serviceWorker.register).not.toHaveBeenCalled();
  });

  it('replaces a subscription made with another key', async () => {
    const b = fakeBrowser({ permission: 'granted', existing: true });
    b.subscription.options.applicationServerKey = new ArrayBuffer(65);
    await browser.subscribe(KEY);
    expect(b.subscription.unsubscribe).toHaveBeenCalled();
    expect(b.pushManager.subscribe).toHaveBeenCalled();
  });

  it('finds the current subscription without registering anything', async () => {
    const b = fakeBrowser({ existing: true });
    expect(await browser.current()).toEqual({ endpoint: 'https://push.example.test/abc', p256dh: 'cDI1NmRo', auth: 'YXV0aC1zZWNyZXQtMTZieQ' });
    expect(b.serviceWorker.getRegistration).toHaveBeenCalledWith('/push-worker/');
    expect(b.serviceWorker.register).not.toHaveBeenCalled();
  });

  it('says why push cannot work here', () => {
    fakeBrowser();
    expect(browser.unsupported()).toBeNull();
    vi.stubGlobal('isSecureContext', false);
    expect(browser.unsupported()).toBe('insecure');
    vi.stubGlobal('isSecureContext', true);
    const ua = vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue('Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X)');
    expect(browser.unsupported()).toBe('homeScreen');
    ua.mockRestore();
  });
});
