/** countPrefix is the prefix this feature puts on the tab title for a
 * count: `(2) ` in `(2) Pulsix` (backlog 2.148, R7). */
function countPrefix(count: number): string {
  return `(${count}) `;
}

/** withCount puts `(count) ` in front of the page's own title. The number
 * needs no translation and stays the first thing a screen reader
 * announces, short on purpose. */
export function withCount(title: string, count: number): string {
  return countPrefix(count) + title;
}

/** withoutCount takes off exactly the prefix withCount put on for this
 * count and nothing else, so a page title that itself starts with a
 * number in brackets survives (review 2.148, finding 2). A title without
 * that prefix (the page replaced it meanwhile) is left as it is. */
export function withoutCount(title: string, count: number): string {
  const prefix = countPrefix(count);
  return title.startsWith(prefix) ? title.slice(prefix.length) : title;
}
