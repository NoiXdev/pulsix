/** Which marks the tab icon carries (backlog 2.148). */
export interface TabMarks {
  /** Run requests wait for this person's approval. */
  requests: boolean;
  /** Open alerts nobody has acknowledged or muted. */
  alerts: boolean;
}

/** The pending-request dot: the accent of the navigation badge that shows
 * the same number (R5). */
export const REQUEST_DOT = '#00E5FF';
/** The open-alert dot: the crit colour alerts carry everywhere else. */
export const ALERT_DOT = '#F87171';
/** The ring around each dot, the icon's own ink, so a dot reads on a light
 * and on a dark tab strip alike. */
const RING = '#0E1117';

/** svgDataUrl turns SVG markup into a data URL. encodeURIComponent leaves
 * no `&`, `<`, `>` or `"` behind, so the result can also stand in a
 * double-quoted XML attribute. */
export function svgDataUrl(svg: string): string {
  return `data:image/svg+xml,${encodeURIComponent(svg)}`;
}

function dot(cx: number, cy: number, fill: string): string {
  return `<circle cx="${cx}" cy="${cy}" r="12" fill="${fill}" stroke="${RING}" stroke-width="4"/>`;
}

/**
 * markedIconSvg draws the marks over the original icon: the original is
 * embedded whole as an image (whatever its own viewBox), the request dot
 * sits top right and the alert dot bottom right, each in its own place
 * whether or not the other is drawn, so a dot means the same thing alone or
 * together (R5).
 */
export function markedIconSvg(original: string, marks: TabMarks): string {
  const dots = (marks.requests ? dot(50, 14, REQUEST_DOT) : '') + (marks.alerts ? dot(50, 50, ALERT_DOT) : '');
  return (
    '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" width="64" height="64">' +
    `<image href="${svgDataUrl(original)}" width="64" height="64"/>${dots}</svg>`
  );
}
