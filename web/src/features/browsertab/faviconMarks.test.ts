import { describe, expect, it } from 'vitest';
import { ALERT_DOT, REQUEST_DOT, markedIconSvg, svgDataUrl } from './faviconMarks.ts';

const ORIGINAL = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><rect width="64" height="64" fill="#0E1117"/></svg>';

function parse(svg: string) {
  return new DOMParser().parseFromString(svg, 'image/svg+xml');
}

describe('markedIconSvg', () => {
  it('embeds the original icon whole', () => {
    const doc = parse(markedIconSvg(ORIGINAL, { requests: true, alerts: false }));
    const image = doc.querySelector('image');
    expect(image?.getAttribute('href')).toBe(svgDataUrl(ORIGINAL));
  });

  it.each([
    [{ requests: true, alerts: false }, [REQUEST_DOT]],
    [{ requests: false, alerts: true }, [ALERT_DOT]],
    [{ requests: true, alerts: true }, [REQUEST_DOT, ALERT_DOT]],
  ])('draws one dot per mark (%j)', (marks, fills) => {
    const doc = parse(markedIconSvg(ORIGINAL, marks));
    expect([...doc.querySelectorAll('circle')].map((c) => c.getAttribute('fill'))).toEqual(fills);
  });

  it('keeps each dot in its own place whether or not the other is drawn', () => {
    const place = (svg: string, fill: string) => {
      const c = parse(svg).querySelector(`circle[fill="${fill}"]`);
      return [c?.getAttribute('cx'), c?.getAttribute('cy')];
    };
    const both = markedIconSvg(ORIGINAL, { requests: true, alerts: true });
    expect(place(markedIconSvg(ORIGINAL, { requests: true, alerts: false }), REQUEST_DOT)).toEqual(place(both, REQUEST_DOT));
    expect(place(markedIconSvg(ORIGINAL, { requests: false, alerts: true }), ALERT_DOT)).toEqual(place(both, ALERT_DOT));
    expect(place(both, REQUEST_DOT)).not.toEqual(place(both, ALERT_DOT));
  });

  it('is well-formed even when the original carries characters that need escaping', () => {
    const tricky = '<svg xmlns="http://www.w3.org/2000/svg"><title>A & "B" <C></title></svg>';
    const doc = parse(markedIconSvg(tricky, { requests: true, alerts: false }));
    expect(doc.querySelector('parsererror')).toBeNull();
    expect(doc.querySelector('image')?.getAttribute('href')).toBe(svgDataUrl(tricky));
  });
});
