import type { Tone } from '../../ui/badge.tsx';
import { slugify } from '../../lib/slug.ts';

/** The words a page's address may not be (internal/statuspages, plan R2). */
const RESERVED = ['www', 'api', 'status', 'admin', 'app', 'mail'];

/**
 * statusSlug suggests a page address from its name, held to the server's
 * rule (internal/statuspages.ValidateSlug): 3 to 40 lower-case letters,
 * digits and hyphens, starting with a letter, not ending with a hyphen,
 * not a reserved word. Empty when the name yields nothing.
 */
export function statusSlug(name: string): string {
  let s = slugify(name);
  if (s === '') return '';
  if (!/^[a-z]/.test(s)) s = `status-${s}`;
  if (s === 'status') s = 'status-page';
  else if (s.length < 3 || RESERVED.includes(s)) s = `${s}-status`;
  return s.slice(0, 40).replace(/-+$/, '');
}

/** moved is ids with id swapped with its neighbour in direction dir (-1
 * up, 1 down), or null when it cannot move. */
export function moved(ids: readonly string[], id: string, dir: -1 | 1): string[] | null {
  const i = ids.indexOf(id);
  const j = i + dir;
  if (i < 0 || j < 0 || j >= ids.length) return null;
  const out = [...ids];
  [out[i], out[j]] = [out[j], out[i]];
  return out;
}

/** The pill tone of each public state. */
export const STATE_TONE: Record<string, Tone> = {
  operational: 'ok',
  degraded: 'warn',
  outage: 'crit',
  no_data: 'unknown',
  maintenance: 'maintenance',
};

/** The keys of a page's label overrides, in the order the editor lists
 * them (plan 5C-1 R8). */
export const LABEL_KEYS = ['operational', 'degraded', 'outage', 'maintenance', 'no_data', 'banner'] as const;
export type LabelKey = (typeof LABEL_KEYS)[number];
export type LabelSet = Partial<Record<LabelKey, string>>;

/** normalizeAccent is the accent as the server stores it (#rrggbb in
 * lower case), '' for none, or null when it is not six hex digits. */
export function normalizeAccent(input: string): string | null {
  const s = input.trim();
  if (s === '') return '';
  return /^#?[0-9a-fA-F]{6}$/.test(s) ? `#${s.replace(/^#/, '').toLowerCase()}` : null;
}

function luminance(hex: string): number {
  const v = parseInt(hex.slice(1), 16);
  const channel = (c: number) => {
    const s = c / 255;
    return s <= 0.04045 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
  };
  return 0.2126 * channel((v >> 16) & 0xff) + 0.7152 * channel((v >> 8) & 0xff) + 0.0722 * channel(v & 0xff);
}

/** contrast is the WCAG ratio of two #rrggbb colours. */
export function contrast(a: string, b: string): number {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
}

/** textOn mirrors the server's choice of text on an accent
 * (statuspages.TextOn) for the live preview: black or white, whichever
 * contrasts more. The server decides what the page shows. */
export function textOn(accent: string): 'black' | 'white' {
  return contrast(accent, '#000000') > contrast(accent, '#ffffff') ? 'black' : 'white';
}

/** trimLabels drops empty overrides, so an unchanged field keeps the
 * default. */
export function trimLabels(set: LabelSet): LabelSet {
  const out: LabelSet = {};
  for (const k of LABEL_KEYS) {
    const v = set[k]?.trim();
    if (v) out[k] = v;
  }
  return out;
}

/** toBase64 encodes bytes for the logo upload. */
export function toBase64(bytes: Uint8Array): string {
  let s = '';
  for (let i = 0; i < bytes.length; i += 0x8000) s += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  return btoa(s);
}
