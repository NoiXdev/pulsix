import { describe, expect, it } from 'vitest';
import { en } from '../../i18n/en/index.ts';
import { de } from '../../i18n/de/index.ts';
import { itemHref, itemText } from './itemText.ts';

const single = { summary: false, count: 1 } as const;

describe('itemText', () => {
  it('names the host and the check of an alert', () => {
    expect(itemText(en.inbox, { ...single, event: 'alert_critical', subject: { host: 'web-1', check: 'disk', item: '/var' } })).toBe('Critical: disk /var on web-1');
    expect(itemText(en.inbox, { ...single, event: 'alert_unknown', subject: { host: 'web-1' } })).toBe('web-1 is unreachable');
    expect(itemText(de.inbox, { ...single, event: 'alert_resolved', subject: { host: 'web-1', check: 'cpu' } })).toBe('Behoben: cpu auf web-1');
  });

  it('names a request by its kind and template, and devices by their count', () => {
    expect(itemText(en.inbox, { ...single, event: 'run_request_waiting', subject: { request_kind: 'retry_failed', template: 'deploy' } })).toBe(
      'Retry request waits for approval: deploy',
    );
    expect(itemText(de.inbox, { ...single, event: 'run_request_waiting', subject: { request_kind: 'new_kind' } })).toBe('Anfrage wartet auf Freigabe');
    expect(itemText(en.inbox, { ...single, event: 'device_waiting', subject: { devices: 3 } })).toBe('3 devices wait for approval');
    expect(itemText(en.inbox, { ...single, event: 'run_failed', subject: {} })).toBe('A run failed');
  });

  it('counts a summary', () => {
    expect(itemText(en.inbox, { summary: true, count: 37, event: 'alert_critical', subject: {} })).toBe('37 critical alerts');
    expect(itemText(de.inbox, { summary: true, count: 4, event: 'run_failed', subject: {} })).toBe('4 Läufe fehlgeschlagen');
    // Device notices count devices, never notices.
    expect(itemText(en.inbox, { summary: true, count: 2, event: 'device_waiting', subject: { devices: 9 } })).toBe('9 devices wait for approval');
  });
});

describe('itemText in English, every event', () => {
  it.each([
    ['alert_warning', { host: 'web-1', check: 'disk', item: '/' }, 'Warning: disk / on web-1'],
    ['alert_unknown', { host: 'web-1', check: 'ping' }, 'Unreachable or unknown: ping on web-1'],
    ['alert_resolved', { host: 'web-1', check: 'cpu' }, 'Resolved: cpu on web-1'],
    ['alert_resolved', { host: 'web-1' }, 'Resolved: web-1'],
    ['run_request_waiting', { request_kind: 'run' }, 'Run request waits for approval'],
    ['run_failed', { template: 'deploy' }, 'Run failed: deploy'],
  ] as const)('names a single %s', (event, subject, text) => {
    expect(itemText(en.inbox, { ...single, event, subject })).toBe(text);
  });

  it.each([
    ['alert_warning', '5 warnings'],
    ['alert_unknown', '5 hosts or agents unreachable'],
    ['alert_resolved', '5 alerts resolved'],
    ['run_request_waiting', '5 run requests wait for approval'],
    ['run_failed', '5 runs failed'],
  ] as const)('counts a %s summary', (event, text) => {
    expect(itemText(en.inbox, { summary: true, count: 5, event, subject: {} })).toBe(text);
  });
});

describe('itemHref', () => {
  it('opens a link under the organization and refuses one that leaves it', () => {
    expect(itemHref('acme', 'alerts?host=h1')).toBe('/o/acme/alerts?host=h1');
    expect(itemHref('acme', 'agents#waiting')).toBe('/o/acme/agents#waiting');
    expect(itemHref('acme', 'https://evil.example')).toBe('/o/acme/hosts');
    expect(itemHref('acme', '//evil.example')).toBe('/o/acme/hosts');
    expect(itemHref('acme', '../other')).toBe('/o/acme/hosts');
  });
});
