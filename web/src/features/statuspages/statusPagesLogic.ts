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
