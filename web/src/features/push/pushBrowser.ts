/**
 * pushBrowser is the browser's side of push (backlog 4.44c): the service
 * worker, the browser's permission and its subscription. It never fetches
 * from the API; the hooks in api/hooks/usePush.ts do.
 *
 * The worker is /push-worker.js registered with the scope /push-worker/,
 * a path no page uses, so it controls no page and cannot interfere with
 * loading the app or with its update notice (backlog 3.95).
 */

export const WORKER_URL = '/push-worker.js';
export const WORKER_SCOPE = '/push-worker/';

/** What PushSubscription.toJSON gives, as the API takes it. */
export interface BrowserSubscription {
  endpoint: string;
  p256dh: string;
  auth: string;
}

/** Why this browser cannot take push here, or null when it can. */
export type Unsupported = 'insecure' | 'homeScreen' | 'browser';

/** isAppleMobile: an iPhone or iPad, including an iPad that says it is a
 * Mac. */
function isAppleMobile(): boolean {
  const ua = navigator.userAgent;
  return /iPhone|iPad|iPod/.test(ua) || (/Macintosh/.test(ua) && navigator.maxTouchPoints > 1);
}

/** isStandalone: opened from the home screen. */
function isStandalone(): boolean {
  const nav = navigator as Navigator & { standalone?: boolean };
  return nav.standalone === true || (typeof window.matchMedia === 'function' && window.matchMedia('(display-mode: standalone)').matches);
}

/** unsupported says why push cannot work in this browser here: only over
 * HTTPS; on iPhone and iPad only from the home screen; and only in a
 * browser with service workers and the Push API. */
export function unsupported(): Unsupported | null {
  if (!window.isSecureContext) return 'insecure';
  const capable = 'serviceWorker' in navigator && 'PushManager' in window && 'Notification' in window;
  if (isAppleMobile() && !isStandalone()) return 'homeScreen';
  return capable ? null : 'browser';
}

/** permission is the browser's notification permission for this site. */
export function permission(): NotificationPermission | 'unsupported' {
  return 'Notification' in window ? Notification.permission : 'unsupported';
}

function toBytes(base64url: string): Uint8Array<ArrayBuffer> {
  const b64 = base64url.replace(/-/g, '+').replace(/_/g, '/') + '='.repeat((4 - (base64url.length % 4)) % 4);
  const raw = atob(b64);
  const out = new Uint8Array(new ArrayBuffer(raw.length));
  for (let i = 0; i < raw.length; i++) out[i] = raw.charCodeAt(i);
  return out;
}

function toBase64url(buf: ArrayBuffer | null): string {
  if (!buf) return '';
  let s = '';
  for (const b of new Uint8Array(buf)) s += String.fromCharCode(b);
  return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

function sameKey(a: ArrayBuffer | null | undefined, b: Uint8Array): boolean {
  if (!a || a.byteLength !== b.byteLength) return false;
  const x = new Uint8Array(a);
  return x.every((v, i) => v === b[i]);
}

/** registration registers the worker (or finds it) and waits until it is
 * active: navigator.serviceWorker.ready never settles for a worker that
 * controls no page. */
async function registration(): Promise<ServiceWorkerRegistration> {
  const reg = await navigator.serviceWorker.register(WORKER_URL, { scope: WORKER_SCOPE });
  if (reg.active) return reg;
  const worker = reg.installing ?? reg.waiting;
  if (worker) {
    await new Promise<void>((resolve, reject) => {
      const done = () => {
        if (worker.state === 'activated') resolve();
        else if (worker.state === 'redundant') reject(new Error('the push worker did not start'));
      };
      worker.addEventListener('statechange', done);
      done();
    });
  }
  return reg;
}

async function currentRaw(): Promise<PushSubscription | null> {
  if (!('serviceWorker' in navigator)) return null;
  const reg = await navigator.serviceWorker.getRegistration(WORKER_SCOPE);
  if (!reg) return null;
  return reg.pushManager.getSubscription();
}

function toJSON(sub: PushSubscription): BrowserSubscription {
  return { endpoint: sub.endpoint, p256dh: toBase64url(sub.getKey('p256dh')), auth: toBase64url(sub.getKey('auth')) };
}

/** current is this browser's subscription with its keys, if it has one;
 * it never registers the worker or asks for anything. The keys prove to
 * the server that this browser holds the subscription (4.44c fix round 1,
 * F5). */
export async function current(): Promise<BrowserSubscription | null> {
  const sub = await currentRaw();
  return sub ? toJSON(sub) : null;
}

/** subscribe asks for the browser's permission and subscribes it with the
 * installation's key; a subscription made with another key is replaced.
 * It answers null when the person did not allow notifications. */
export async function subscribe(publicKey: string): Promise<BrowserSubscription | null> {
  const granted = Notification.permission === 'granted' || (await Notification.requestPermission()) === 'granted';
  if (!granted) return null;
  const key = toBytes(publicKey);
  const reg = await registration();
  let sub = await reg.pushManager.getSubscription();
  if (sub && !sameKey(sub.options.applicationServerKey, key)) {
    await sub.unsubscribe();
    sub = null;
  }
  sub ??= await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: key });
  return toJSON(sub);
}

/** forget unsubscribes this browser locally, best effort. */
export async function forget(): Promise<void> {
  try {
    const sub = await currentRaw();
    await sub?.unsubscribe();
  } catch {
    /* the server forgets it either way */
  }
}
