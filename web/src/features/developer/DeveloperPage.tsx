import { useNavigate, useParams, useSearch } from '@tanstack/react-router';
import { useOrg } from '../../api/hooks/useOrgs.ts';
import { useT } from '../../i18n/useT.ts';
import { PageTabs, type PageTabItem } from '../../ui/page-tabs.tsx';
import { ApiTab } from './ApiTab.tsx';
import { McpTab } from './McpTab.tsx';
import { DEVELOPER_PANEL_ID, developerTabId, parseDeveloperTab, type DeveloperTab } from './developerTabs.ts';

/**
 * DeveloperPage is the Developer area (backlog 2.153): the API tab points to
 * the API explorer the manager serves (a link, not a frame: the explorer
 * keeps its own policy that forbids framing), the MCP tab is the catalogue
 * of the assistant's tools. Every member opens it; the open tab lives in
 * `?tab=`.
 */
export function DeveloperPage() {
  const { org } = useParams({ strict: false }) as { org: string };
  const search = useSearch({ strict: false }) as { tab?: unknown };
  const navigate = useNavigate();
  const t = useT();
  const d = t.developer;
  const role = useOrg(org).data?.org.role;
  const tab = parseDeveloperTab(search.tab);

  function select(next: DeveloperTab, via: 'click' | 'key') {
    void navigate({ to: '/o/$org/developer', params: { org }, search: { tab: next === 'api' ? undefined : next }, replace: via === 'key' });
  }

  const tabs: PageTabItem<DeveloperTab>[] = [
    { id: 'api', label: d.tabs.api },
    { id: 'mcp', label: d.tabs.mcp },
  ];
  return (
    <>
      <div className="flex flex-col gap-2">
        <h1 className="text-xl font-semibold">{d.title}</h1>
        <span className="text-[13px] text-muted-foreground">{d.summary}</span>
      </div>
      <PageTabs label={d.tabsLabel} tabs={tabs} active={tab} onSelect={select} tabId={developerTabId} panelId={DEVELOPER_PANEL_ID} />
      <div role="tabpanel" id={DEVELOPER_PANEL_ID} aria-labelledby={developerTabId(tab)} className="flex flex-col gap-5">
        {tab === 'api' ? <ApiTab org={org} role={role} /> : <McpTab org={org} role={role} />}
      </div>
    </>
  );
}
