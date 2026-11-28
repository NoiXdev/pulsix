import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { renderHook, waitFor } from '@testing-library/react';
import { svgDataUrl } from './faviconMarks.ts';
import { useTabAttention, type TabAttention } from './useTabAttention.ts';

const ORIGINAL = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"/>';

let svgLink: HTMLLinkElement;
let pngLink: HTMLLinkElement;

function addLink(attrs: Record<string, string>) {
  const link = document.createElement('link');
  for (const [k, v] of Object.entries(attrs)) link.setAttribute(k, v);
  document.head.appendChild(link);
  return link;
}

beforeEach(() => {
  document.title = 'Pulsix';
  svgLink = addLink({ rel: 'icon', href: '/favicon.svg', type: 'image/svg+xml' });
  pngLink = addLink({ rel: 'icon', href: '/favicon-32.png', type: 'image/png', sizes: '32x32' });
});

afterEach(() => {
  svgLink.remove();
  pngLink.remove();
  document.title = '';
});

const loadOk = () => vi.fn(async () => ORIGINAL);

function marked() {
  return svgLink.getAttribute('href')?.startsWith('data:image/svg+xml,') ?? false;
}

describe('useTabAttention', () => {
  it('prefixes the title with the pending count and marks the icon', async () => {
    const load = loadOk();
    renderHook(() => useTabAttention({ pendingRequests: 2 }, load));
    expect(document.title).toBe('(2) Pulsix');
    await waitFor(() => expect(marked()).toBe(true));
    expect(load).toHaveBeenCalledWith('http://localhost:3000/favicon.svg');
    // The PNG icons stay as they are (R8).
    expect(pngLink.getAttribute('href')).toBe('/favicon-32.png');
  });

  it('marks the icon but leaves the title alone for open alerts only', async () => {
    renderHook(() => useTabAttention({ openAlerts: 3 }, loadOk()));
    await waitFor(() => expect(marked()).toBe(true));
    expect(document.title).toBe('Pulsix');
  });

  it('changes nothing when nothing is pending or the counts are unknown', async () => {
    const load = loadOk();
    renderHook(() => useTabAttention({ pendingRequests: 0, openAlerts: undefined }, load));
    await new Promise((r) => setTimeout(r, 10));
    expect(document.title).toBe('Pulsix');
    expect(svgLink.getAttribute('href')).toBe('/favicon.svg');
    expect(load).not.toHaveBeenCalled();
  });

  it('restores title and icon when the counts drop to zero', async () => {
    const { rerender } = renderHook((p: TabAttention) => useTabAttention(p, loadOk()), {
      initialProps: { pendingRequests: 2, openAlerts: 1 },
    });
    await waitFor(() => expect(marked()).toBe(true));
    rerender({ pendingRequests: 0, openAlerts: 0 });
    expect(document.title).toBe('Pulsix');
    expect(svgLink.getAttribute('href')).toBe('/favicon.svg');
  });

  it('follows a changing count and redraws the icon from the original once', async () => {
    const load = loadOk();
    const { rerender } = renderHook((p: TabAttention) => useTabAttention(p, load), { initialProps: { pendingRequests: 2 } as TabAttention });
    await waitFor(() => expect(marked()).toBe(true));
    const requestsOnly = svgLink.getAttribute('href');
    rerender({ pendingRequests: 5, openAlerts: 1 });
    expect(document.title).toBe('(5) Pulsix');
    await waitFor(() => expect(svgLink.getAttribute('href')).not.toBe(requestsOnly));
    expect(marked()).toBe(true);
    expect(load).toHaveBeenCalledTimes(1);
  });

  it('restores title and icon on unmount', async () => {
    const { unmount } = renderHook(() => useTabAttention({ pendingRequests: 4, openAlerts: 2 }, loadOk()));
    await waitFor(() => expect(marked()).toBe(true));
    unmount();
    expect(document.title).toBe('Pulsix');
    expect(svgLink.getAttribute('href')).toBe('/favicon.svg');
  });

  it('leaves the icon alone when the original cannot be loaded', async () => {
    const load = vi.fn(async () => {
      throw new Error('offline');
    });
    renderHook(() => useTabAttention({ pendingRequests: 1 }, load));
    await waitFor(() => expect(load).toHaveBeenCalled());
    await new Promise((r) => setTimeout(r, 10));
    expect(svgLink.getAttribute('href')).toBe('/favicon.svg');
    expect(document.title).toBe('(1) Pulsix');
  });

  it('retries the icon load on the next change after a failed one', async () => {
    const load = vi
      .fn<(url: string) => Promise<string>>()
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValue(ORIGINAL);
    const { rerender } = renderHook((p: TabAttention) => useTabAttention(p, load), { initialProps: { pendingRequests: 1 } as TabAttention });
    await waitFor(() => expect(load).toHaveBeenCalledTimes(1));
    await new Promise((r) => setTimeout(r, 10));
    expect(marked()).toBe(false);
    rerender({ pendingRequests: 1, openAlerts: 1 });
    await waitFor(() => expect(marked()).toBe(true));
    expect(load).toHaveBeenCalledTimes(2);
  });

  it("puts back a page title that itself starts with a count, stripping only the hook's own prefix", () => {
    document.title = '(3) Inbox';
    const { rerender, unmount } = renderHook((p: TabAttention) => useTabAttention(p, loadOk()), {
      initialProps: { pendingRequests: 2 } as TabAttention,
    });
    expect(document.title).toBe('(2) (3) Inbox');
    rerender({ pendingRequests: 5 });
    expect(document.title).toBe('(5) (3) Inbox');
    rerender({ pendingRequests: 0 });
    expect(document.title).toBe('(3) Inbox');
    rerender({ pendingRequests: 1 });
    unmount();
    expect(document.title).toBe('(3) Inbox');
  });

  it('ignores an icon load that finishes after the marks cleared', async () => {
    let resolve: (svg: string) => void = () => {};
    const load = vi.fn(() => new Promise<string>((r) => (resolve = r)));
    const { rerender } = renderHook((p: TabAttention) => useTabAttention(p, load), { initialProps: { pendingRequests: 1 } as TabAttention });
    rerender({ pendingRequests: 0 });
    resolve(ORIGINAL);
    await new Promise((r) => setTimeout(r, 10));
    expect(svgLink.getAttribute('href')).toBe('/favicon.svg');
  });

  it('does nothing to the icon when the page has no SVG icon', async () => {
    svgLink.remove();
    const load = loadOk();
    renderHook(() => useTabAttention({ pendingRequests: 1 }, load));
    await new Promise((r) => setTimeout(r, 10));
    expect(load).not.toHaveBeenCalled();
    expect(pngLink.getAttribute('href')).toBe('/favicon-32.png');
  });

  it('draws the marks on the original icon', async () => {
    renderHook(() => useTabAttention({ pendingRequests: 1 }, loadOk()));
    await waitFor(() => expect(marked()).toBe(true));
    const svg = decodeURIComponent(svgLink.getAttribute('href')!.slice('data:image/svg+xml,'.length));
    expect(svg).toContain(svgDataUrl(ORIGINAL));
  });
});
