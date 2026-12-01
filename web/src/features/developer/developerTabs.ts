/** The Developer page's tabs (backlog 2.153), in the order the strip shows
 * them: the API (the explorer) and MCP (the assistant tool catalogue). */
export const DEVELOPER_TABS = ['api', 'mcp'] as const;

export type DeveloperTab = (typeof DEVELOPER_TABS)[number];

/** The Developer page's search params: the open tab, absent for API. */
export interface DeveloperSearch {
  tab?: Exclude<DeveloperTab, 'api'>;
}

/** parseDeveloperTab reads `?tab=`: a tab the page has, else API. */
export function parseDeveloperTab(raw: unknown): DeveloperTab {
  return typeof raw === 'string' && (DEVELOPER_TABS as readonly string[]).includes(raw) ? (raw as DeveloperTab) : 'api';
}

/** validateDeveloperSearch is the route's validateSearch: API is the
 * default, so it (and anything unknown) stays out of the URL. */
export function validateDeveloperSearch(search: Record<string, unknown>): DeveloperSearch {
  const tab = parseDeveloperTab(search.tab);
  return { tab: tab === 'api' ? undefined : tab };
}

/** The id of a tab's button, which labels the tab panel. */
export const developerTabId = (id: DeveloperTab) => `developer-tab-${id}`;

/** The id of the tab panel. */
export const DEVELOPER_PANEL_ID = 'developer-panel';
