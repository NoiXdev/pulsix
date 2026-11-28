/** The count prefix this feature puts on the tab title, and nothing else:
 * `(2) Pulsix` (backlog 2.148, R7). */
const COUNT_PREFIX = /^\(\d+\) /;

/** withoutCount is the title without this feature's count prefix: the title
 * the page itself set. */
export function withoutCount(title: string): string {
  return title.replace(COUNT_PREFIX, '');
}

/** withCount puts `(count) ` in front of the page's own title, replacing a
 * prefix written earlier; a count of zero gives the page's title back. The
 * number needs no translation and stays the first thing a screen reader
 * announces, short on purpose. */
export function withCount(title: string, count: number): string {
  const base = withoutCount(title);
  return count > 0 ? `(${count}) ${base}` : base;
}
