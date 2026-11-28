import { useEffect, useRef } from 'react';
import { markedIconSvg, svgDataUrl } from './faviconMarks.ts';
import { withCount, withoutCount } from './tabTitle.ts';

/** What the browser tab shows for the open organization (backlog 2.148).
 * Undefined is "not known or not for this person" and shows nothing. */
export interface TabAttention {
  /** Run requests waiting for approval, for a person who may approve. */
  pendingRequests?: number;
  /** Open, unacknowledged, unmuted alerts, for a person who reads alerts. */
  openAlerts?: number;
}

/** IconLoader reads the original icon's SVG markup from its URL. */
export type IconLoader = (url: string) => Promise<string>;

/** fetchIcon reads the icon the page already links, a same-origin static
 * file the browser has most likely cached. */
export const fetchIcon: IconLoader = async (url) => {
  const res = await fetch(url);
  if (!res.ok) throw new Error(`load tab icon: HTTP ${res.status}`);
  return res.text();
};

/** The page's SVG icon link, the only one redrawn (R8): the PNG links stay
 * as they are for a browser that cannot show an SVG icon. */
function svgIconLink(): HTMLLinkElement | null {
  return document.head.querySelector<HTMLLinkElement>('link[rel~="icon"][type="image/svg+xml"]');
}

/**
 * useTabAttention shows the pending run requests and open alerts in the
 * browser tab: the request count as a `(n) ` title prefix (alerts stay off
 * the title, R6), and the icon redrawn with a dot per kind (R5). Everything
 * is put back when the counts drop to zero and on unmount, which is also
 * what an organization switch (the counts restart undefined) and a logout
 * (the organization layout goes away) come to (R10).
 */
export function useTabAttention({ pendingRequests, openAlerts }: TabAttention, loadIcon: IconLoader = fetchIcon) {
  const pending = pendingRequests ?? 0;
  useEffect(() => {
    if (pending <= 0) return;
    document.title = withCount(document.title, pending);
    return () => {
      // Only the prefix written above comes off (review finding 2).
      document.title = withoutCount(document.title, pending);
    };
  }, [pending]);

  const requests = pending > 0;
  const alerts = (openAlerts ?? 0) > 0;
  // The original icon, read once per mount; the cleanup below always puts
  // the original href back before the next run, so the link names it here.
  // A read that failed is forgotten, so the next run asks again (review
  // finding 1) instead of leaving the dot off until the layout remounts.
  const original = useRef<{ href: string; svg: Promise<string> } | null>(null);
  useEffect(() => {
    if (!requests && !alerts) return;
    const link = svgIconLink();
    const href = link?.getAttribute('href');
    if (!link || !href) return;
    if (original.current?.href !== href) original.current = { href, svg: loadIcon(link.href) };
    const loading = original.current;
    let live = true;
    loading.svg.then(
      (svg) => {
        if (live) link.setAttribute('href', svgDataUrl(markedIconSvg(svg, { requests, alerts })));
      },
      // An icon that cannot be read stays as it is for now (R9).
      () => {
        if (original.current === loading) original.current = null;
      },
    );
    return () => {
      live = false;
      link.setAttribute('href', href);
    };
  }, [requests, alerts, loadIcon]);
}
