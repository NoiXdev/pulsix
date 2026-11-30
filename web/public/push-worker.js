/*
 * Pulsix push worker (backlog 4.44c). It is registered with the scope
 * /push-worker/, a path no page uses, so it controls no page: it never
 * sits between the app and the server, caches nothing and cannot get in
 * the way of loading the app or of its update notice. It does two things:
 * show a notification the server pushed, and open its page on a click.
 *
 * The payload is { title, body, url, tag }: names only, never values.
 */
'use strict';

/**
 * Only a page of this origin is opened: the URL is resolved against the
 * origin and refused unless its origin is the same, so "//elsewhere",
 * "/\\elsewhere", another host and "javascript:" all open the app instead
 * (backlog 4.44c fix round 1, F3).
 */
function samePage(raw) {
  const home = self.location.origin + '/';
  if (typeof raw !== 'string') return home;
  try {
    const u = new URL(raw, self.location.origin);
    return u.origin === self.location.origin ? u.href : home;
  } catch {
    return home;
  }
}

self.addEventListener('install', () => self.skipWaiting());

self.addEventListener('push', (event) => {
  let data = {};
  try {
    data = event.data ? event.data.json() : {};
  } catch {
    data = {};
  }
  const title = typeof data.title === 'string' && data.title ? data.title : 'Pulsix';
  const options = {
    body: typeof data.body === 'string' ? data.body : '',
    icon: '/apple-touch-icon.png',
    data: { url: samePage(typeof data.url === 'string' ? data.url : '/') },
  };
  if (typeof data.tag === 'string' && data.tag) options.tag = data.tag;
  event.waitUntil(self.registration.showNotification(title, options));
});

self.addEventListener('notificationclick', (event) => {
  event.notification.close();
  const url = samePage((event.notification.data && event.notification.data.url) || '/');
  // The worker controls no page, so it cannot steer an open tab; it opens
  // the page in a new one.
  event.waitUntil(self.clients.openWindow(url));
});
