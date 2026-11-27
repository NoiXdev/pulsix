import type { Guest } from '../../api/types.ts';
import type { Tone } from '../../ui/badge.tsx';
import type { Format } from '../../i18n/format.ts';

const UNITS = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'];

/** bytes writes a size in binary units: "1.5 GiB". */
export function bytes(fmt: Format, n: number): string {
  let v = n;
  let i = 0;
  while (v >= 1024 && i < UNITS.length - 1) {
    v /= 1024;
    i++;
  }
  return `${fmt.number(v, { maximumFractionDigits: i === 0 ? 0 : 1 })} ${UNITS[i]}`;
}

/** percent writes a share 0..1 as "12 %"-style text in the locale. */
export function percent(fmt: Format, share: number): string {
  return fmt.number(share, { style: 'percent', maximumFractionDigits: 0 });
}

/** statusTone colours a guest's state: running is ok, a guest that should
 * run and does not is critical, anything else is neutral. */
export function statusTone(g: Pick<Guest, 'status' | 'should_run'>): Tone {
  if (g.status === 'running') return 'ok';
  return g.should_run ? 'crit' : 'unknown';
}


/** labelOf names key from a catalogue map, or shows key itself: only the
 * map's own keys count, so an agent-supplied "constructor" is just text
 * (fix round 1, M9). */
export function labelOf(map: Record<string, string>, key: string): string {
  return Object.hasOwn(map, key) ? map[key] : key;
}
