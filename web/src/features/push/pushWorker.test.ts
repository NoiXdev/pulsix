import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { describe, expect, it, vi } from 'vitest';

type Listener = (event: unknown) => void;

/** loadWorker runs public/push-worker.js against a fake worker global and
 * returns its listeners and what it asked the browser to do. */
function loadWorker() {
  const listeners: Record<string, Listener> = {};
  const shown: { title: string; options: { body: string; data: { url: string }; tag?: string } }[] = [];
  const opened: string[] = [];
  const self = {
    location: { origin: 'https://pulsix.example.com' },
    addEventListener: (type: string, fn: Listener) => (listeners[type] = fn),
    skipWaiting: vi.fn(),
    registration: {
      showNotification: (title: string, options: (typeof shown)[number]['options']) => {
        shown.push({ title, options });
        return Promise.resolve();
      },
    },
    clients: { openWindow: (url: string) => (opened.push(url), Promise.resolve(null)) },
  };
  const source = readFileSync(join(__dirname, '../../../public/push-worker.js'), 'utf8');
  new Function('self', source)(self);
  return { listeners, shown, opened };
}

function push(w: ReturnType<typeof loadWorker>, data: unknown) {
  w.listeners.push({ data: { json: () => data }, waitUntil: () => {} });
}

function click(w: ReturnType<typeof loadWorker>, url: unknown) {
  w.listeners.notificationclick({ notification: { close: () => {}, data: { url } }, waitUntil: () => {} });
}

describe('push worker', () => {
  it('handles only push and notification clicks', () => {
    expect(Object.keys(loadWorker().listeners).sort()).toEqual(['install', 'notificationclick', 'push']);
  });

  it('shows the pushed notification', () => {
    const w = loadWorker();
    push(w, { title: 'Acme', body: 'Critical: cpu on web-1', url: 'https://pulsix.example.com/o/acme/alerts?host=h' });
    expect(w.shown).toEqual([
      { title: 'Acme', options: { body: 'Critical: cpu on web-1', icon: '/apple-touch-icon.png', data: { url: 'https://pulsix.example.com/o/acme/alerts?host=h' } } },
    ]);
  });

  it('opens only pages of its own origin', () => {
    const w = loadWorker();
    const home = 'https://pulsix.example.com/';
    for (const [url, want] of [
      ['https://pulsix.example.com/o/acme/alerts', 'https://pulsix.example.com/o/acme/alerts'],
      ['/o/acme/runs', 'https://pulsix.example.com/o/acme/runs'],
      ['//evil.example/x', home],
      ['/\\evil.example/x', home],
      ['https://pulsix.example.com//evil.example/x', 'https://pulsix.example.com//evil.example/x'],
      ['https://evil.example/o/acme', home],
      ['javascript:alert(1)', home],
      [42, home],
    ] as const) {
      click(w, url);
      expect(w.opened.at(-1), String(url)).toBe(want);
    }
    // What the push handler stores is checked again on the click.
    push(w, { title: 'x', body: 'y', url: '//evil.example/x' });
    expect(w.shown.at(-1)?.options.data.url).toBe(home);
  });
});
