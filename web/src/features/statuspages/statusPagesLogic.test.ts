import { describe, expect, it } from 'vitest';
import { contrast, moved, normalizeAccent, statusSlug, STATE_TONE, textOn, toBase64, trimLabels } from './statusPagesLogic.ts';

describe('statusSlug', () => {
  it('suggests a valid address from the name', () => {
    expect(statusSlug('Acme GmbH')).toBe('acme-gmbh');
    expect(statusSlug('Köln Status')).toBe('koln-status');
  });
  it('starts with a letter', () => {
    expect(statusSlug('24/7 Support')).toBe('status-24-7-support');
  });
  it('is at least three characters and never a reserved word', () => {
    expect(statusSlug('IT')).toBe('it-status');
    expect(statusSlug('Status')).toBe('status-page');
    expect(statusSlug('Admin')).toBe('admin-status');
    expect(statusSlug('')).toBe('');
    expect(statusSlug('!!!')).toBe('');
  });
  it('stays within 40 characters and does not end with a hyphen', () => {
    const s = statusSlug('9 '.repeat(30));
    expect(s.length).toBeLessThanOrEqual(40);
    expect(s).not.toMatch(/-$/);
    expect(s).toMatch(/^[a-z]/);
  });
});

describe('moved', () => {
  it('swaps an id with its neighbour', () => {
    expect(moved(['a', 'b', 'c'], 'b', -1)).toEqual(['b', 'a', 'c']);
    expect(moved(['a', 'b', 'c'], 'b', 1)).toEqual(['a', 'c', 'b']);
  });
  it('leaves the ends alone', () => {
    expect(moved(['a', 'b'], 'a', -1)).toBeNull();
    expect(moved(['a', 'b'], 'b', 1)).toBeNull();
    expect(moved(['a', 'b'], 'x', 1)).toBeNull();
  });
});

describe('STATE_TONE', () => {
  it('gives maintenance its own tone and no data the grey one', () => {
    expect(STATE_TONE.maintenance).toBe('maintenance');
    expect(STATE_TONE.no_data).toBe('unknown');
    expect(STATE_TONE.outage).toBe('crit');
  });
});

describe('appearance logic (plan 5C-1)', () => {
  it('normalizes accent colours like the server', () => {
    expect(normalizeAccent('')).toBe('');
    expect(normalizeAccent(' #1A7F5A ')).toBe('#1a7f5a');
    expect(normalizeAccent('ffd400')).toBe('#ffd400');
    expect(normalizeAccent('#fff')).toBeNull();
    expect(normalizeAccent('teal')).toBeNull();
  });

  it('picks the text colour by WCAG contrast', () => {
    expect(contrast('#000000', '#ffffff')).toBeCloseTo(21, 5);
    expect(contrast('#767676', '#ffffff')).toBeCloseTo(4.54, 2);
    expect(textOn('#ffd400')).toBe('black');
    expect(textOn('#1a3d8f')).toBe('white');
    expect(textOn('#17803f')).toBe('white');
  });

  it('drops empty label overrides', () => {
    expect(trimLabels({ outage: ' Down ', banner: '  ', degraded: '' })).toEqual({ outage: 'Down' });
  });

  it('encodes bytes as base64', () => {
    expect(toBase64(new Uint8Array([0x89, 0x50, 0x4e, 0x47]))).toBe('iVBORw==');
    expect(toBase64(new Uint8Array(70000)).length).toBe(Math.ceil(70000 / 3) * 4);
  });
});
