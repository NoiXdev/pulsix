/// <reference types="node" />
// Reads the stylesheets from disk: vitest runs with `css: false`, so a CSS
// `?raw` import would arrive empty.
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';
import { contrastRatio, wash } from '@noix-dev/brix-tokens/contrast';
import { perceptualDistance } from '@noix-dev/brix-tokens/perceptual';
import { checkTheme, formatThemeReport } from '@noix-dev/brix-tokens/theme-check';

const here = dirname(fileURLToPath(import.meta.url));
const read = (name: string) => readFileSync(join(here, name), 'utf8');

const THEME = 'brix-theme-pulsix.css';
const LIGHT = "[data-brix-theme='pulsix']";
const DARK = [".dark [data-brix-theme='pulsix']", "[data-brix-theme='pulsix'].dark"];

/**
 * The custom properties a rule declares under `selector`, with every plain
 * `var(--x)` resolved against the same rule. A small reader for this one flat
 * file, not a CSS parser: the theme has no nesting and no at-rules.
 */
function declarations(css: string, selector: string): Record<string, string> {
  const text = css.replace(/\/\*[\s\S]*?\*\//g, '').replace(/\s+/g, ' ');
  const raw: Record<string, string> = {};
  for (const rule of text.matchAll(/([^{}]+)\{([^}]*)\}/g)) {
    const selectors = rule[1]!.split(',').map((s) => s.trim());
    if (!selectors.includes(selector)) continue;
    for (const declaration of rule[2]!.split(';')) {
      const colon = declaration.indexOf(':');
      if (colon > 0) raw[declaration.slice(0, colon).trim()] = declaration.slice(colon + 1).trim();
    }
  }
  const resolve = (token: string, seen: string[] = []): string => {
    const value = raw[token];
    if (value === undefined) throw new Error(`${selector} does not declare ${token}`);
    const alias = /^var\((--[\w-]+)\)$/.exec(value);
    if (alias === null) return value;
    if (seen.includes(token)) throw new Error(`${token} refers back to itself`);
    return resolve(alias[1]!, [...seen, token]);
  };
  return Object.fromEntries(Object.keys(raw).map((token) => [token, resolve(token)]));
}

const MODES = [
  { mode: 'light', selector: LIGHT },
  ...DARK.map((selector) => ({ mode: 'dark', selector })),
] as const;

describe('the pulsix Brix theme', () => {
  it('binds every contract role and passes every measured pairing in both modes', () => {
    const report = checkTheme(read(THEME), { theme: 'pulsix' });
    expect(report.ok, formatThemeReport(report)).toBe(true);
    // Every pair, indicator and set of the contract, measured under all three selectors.
    expect(new Set(report.readings.map((r) => r.selector)).size).toBe(3);
  });

  it('leaves the optional info roles unbound, so info draws in the primary cyan', () => {
    const css = read(THEME);
    expect(css).not.toMatch(/--info(-foreground|-on-wash)?\s*:/);
    expect(checkTheme(css, { theme: 'pulsix' }).partialOptionalRoles).toEqual([]);
  });

  it.each(MODES)(
    'keeps info (the primary) apart from success in the $mode mode ($selector)',
    ({ selector }) => {
      // Brix only records this distance for a theme that leaves info unbound;
      // Pulsix holds it, so an info badge never reads as an ok one.
      const roles = declarations(read(THEME), selector);
      expect(perceptualDistance(roles['--primary']!, roles['--success']!, 'normal')).toBeGreaterThanOrEqual(0.09);
    },
  );

  it.each(DARK)('keeps the Pulsix brand colours in dark mode (%s)', (selector) => {
    const brand = declarations(read('tokens.css'), ':root');
    const dark = declarations(read(THEME), selector);
    const same = (role: string, token: string) => {
      expect(brand[token], token).toBeDefined();
      expect(dark[role]?.toLowerCase(), role).toBe(brand[token]!.toLowerCase());
    };
    same('--background', '--px-ink');
    same('--foreground', '--px-text');
    same('--card', '--px-surface');
    same('--border', '--px-border');
    same('--primary', '--px-accent');
    same('--brand', '--px-accent-dim');
    same('--success', '--px-ok');
    same('--warning', '--px-warn');
    same('--destructive', '--px-crit');
    same('--unknown', '--px-unknown');
    same('--maintenance', '--px-maintenance');
  });

  it('puts light mode on the brand paper and ink', () => {
    const brand = declarations(read('tokens.css'), ':root');
    const light = declarations(read(THEME), LIGHT);
    expect(light['--background']?.toLowerCase()).toBe(brand['--px-paper']?.toLowerCase());
    expect(light['--foreground']?.toLowerCase()).toBe(brand['--px-ink']?.toLowerCase());
    expect(light['--brand']?.toLowerCase()).toBe(brand['--px-accent-dim']?.toLowerCase());
  });
});

/**
 * Pulsix's own tones, which Brix `Badge` and `Timeline` draw as custom tones
 * (`{ wash, ink }`): the ink on a 10% wash of the tone, and the tone itself as
 * a dot. The contract check cannot read a consumer's roles, so they are held
 * here to the floors the contract holds its own state tones to.
 */
describe.each(MODES)('the Pulsix-only tones in the $mode mode ($selector)', ({ selector }) => {
  const TONES = ['--unknown', '--maintenance'];
  const GROUNDS = ['--background', '--card', '--popover'];
  const DOT_GROUNDS = [...GROUNDS, '--muted', '--sidebar'];
  const roles = () => declarations(read(THEME), selector);

  it.each(TONES)('%s: its ink reads at 4.5:1 on a 10% wash over every surface', (tone) => {
    const r = roles();
    for (const ground of GROUNDS) {
      const ratio = contrastRatio(r[`${tone}-on-wash`]!, wash(r[tone]!, r[ground]!, 0.1));
      expect(ratio, `${tone}-on-wash on 10% ${tone} over ${ground}`).toBeGreaterThanOrEqual(4.5);
    }
  });

  it.each(TONES)('%s: its dot reads at 3:1 against every ground it sits on', (tone) => {
    const r = roles();
    for (const ground of DOT_GROUNDS) {
      expect(contrastRatio(r[tone]!, r[ground]!), `${tone} against ${ground}`).toBeGreaterThanOrEqual(3);
    }
  });

  it.each(TONES)('%s: stays apart from the state colours, the info cyan and the other Pulsix tone', (tone) => {
    const r = roles();
    const others = ['--success', '--warning', '--destructive', '--primary', ...TONES].filter((t) => t !== tone);
    for (const other of others) {
      const distance = perceptualDistance(r[tone]!, r[other]!, 'normal');
      expect(distance, `${tone} and ${other}`).toBeGreaterThanOrEqual(0.09);
    }
  });
});
