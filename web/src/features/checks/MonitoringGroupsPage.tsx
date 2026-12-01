import { useEffect, useState, type FormEvent } from 'react';
import { useParams } from '@tanstack/react-router';
import { Layers } from 'lucide-react';
import { Button } from '../../ui/button.tsx';
import { DataList } from '../../ui/data-list/index.ts';
import { ListToolbar, ResetFilters, ResultCount, SearchInput } from '../../ui/list-toolbar.tsx';
import { Tag } from '../../ui/badge.tsx';
import { Dialog } from '../../ui/dialog.tsx';
import { Input } from '../../ui/input.tsx';
import { Label } from '../../ui/label.tsx';
import { QueryLoading } from '../../ui/QueryState.tsx';
import { useQueryGuard } from '../../ui/useQueryGuard.tsx';
import { useT } from '../../i18n/useT.ts';
import { useOrg } from '../../api/hooks/useOrgs.ts';
import { useCreateMonitoringGroup, useMonitoringGroupPreview, useMonitoringGroups, useUpdateMonitoringGroup } from '../../api/hooks/useChecks.ts';
import { may } from '../../lib/roles.ts';
import type { MonitoringGroup } from '../../api/types.ts';
import { useListFilters } from '../lists/filterSearch.ts';
import { useListView } from '../lists/useListView.ts';
import { ChecksTabs } from './ChecksTabs.tsx';
import { GroupMembersDialog } from './GroupMembersDialog.tsx';
import { monitoringGroupColumns } from './monitoringGroupColumns.tsx';
import { MONITORING_GROUPS_FILTERS, filterMonitoringGroups } from './monitoringGroupsSearch.ts';
import { useMonitoringGroupListActions } from './useMonitoringGroupListActions.tsx';

/** How long the selector field stays quiet before the preview asks. The
 * route expands the expression across the organization's whole host
 * table, so a request per keystroke would be a self-inflicted load
 * problem; this is the same 300 ms the schedule editor's preview uses. */
const PREVIEW_DEBOUNCE_MS = 300;

/**
 * MonitoringGroupsPage is the saved host-tag selectors a check definition
 * can bind to (v0.3b-1 spec, GUI): name, selector and priority, with a
 * live match count while typing — "a selector with no visible matches is
 * guesswork". Same permissions as the definitions: a viewer reads, an
 * operator writes. List id `monitoring-groups`: one request, sorted and
 * paged in the browser.
 */
export function MonitoringGroupsPage() {
  const t = useT();
  const { org } = useParams({ strict: false }) as { org: string };
  const orgInfo = useOrg(org);
  const role = orgInfo.data?.org.role;
  const canRead = may(role, 'checks.read');
  const canWrite = may(role, 'checks.write');
  const groups = useMonitoringGroups(org, !!orgInfo.data && canRead);
  const actions = useMonitoringGroupListActions(
    org,
    canWrite,
    (group, onClose) => <GroupDialog org={org} group={group} onClose={onClose} />,
    (group, onClose) => (
      <GroupMembersDialog
        org={org}
        group={group}
        canWrite={canWrite}
        statusPages={{ canRead: may(role, 'statuspages.read'), canWrite: may(role, 'statuspages.write') }}
        onClose={onClose}
      />
    ),
  );
  const columns = monitoringGroupColumns(t);
  const { filters, active, setFilter, reset } = useListFilters(MONITORING_GROUPS_FILTERS);
  const view = useListView('monitoring-groups', columns, { mode: 'client', rowKey: (g) => g.id, resetKey: JSON.stringify(filters) });

  // Built before any early return, and carried by every one of them: a
  // failed list used to replace the whole page, taking ChecksTabs with it
  // and leaving no link back to the definitions but the sidebar (review
  // finding 5).
  const header = (
    <div className="flex flex-col gap-2">
      <h1 className="text-xl font-semibold">{t.checks.title}</h1>
      <ChecksTabs org={org} />
    </div>
  );
  const orgGuard = useQueryGuard(orgInfo);
  const groupsGuard = useQueryGuard(groups);
  const guard = orgGuard ?? groupsGuard;
  if (guard) {
    return (
      <>
        {header}
        {guard}
      </>
    );
  }
  if (!orgInfo.data) {
    return (
      <>
        {header}
        <QueryLoading />
      </>
    );
  }
  if (!canRead) {
    return (
      <>
        {header}
        <p className="text-sm text-muted-foreground">{t.checks.groups.noAccess}</p>
      </>
    );
  }
  if (!groups.data) {
    return (
      <>
        {header}
        <QueryLoading />
      </>
    );
  }
  const list = groups.data.groups ?? [];
  const shown = filterMonitoringGroups(list, filters);
  const { rows, total } = view.view(view.ready ? shown : undefined);

  return (
    <>
      {header}
      <div className="flex items-center justify-between">
        <span className="text-[13px] text-muted-foreground">
          {t.checks.groups.summary(list.length)}
        </span>
        {canWrite && (
          <Button variant="primary" onClick={actions.openNew}>
            <Layers size={15} /> {t.checks.groups.newGroup}
          </Button>
        )}
      </div>
      <DataList
        label={t.checks.groups.label}
        columns={columns}
        rows={rows}
        rowKey={(g) => g.id}
        rowActions={actions.rowActions}
        onRowActivate={actions.edit}
        rowLabel={(g) => g.name}
        loading={!view.ready}
        empty={active ? t.checks.groups.noFilterMatch : t.checks.groups.empty}
        toolbar={
          <ListToolbar count={<ResultCount active={active} shown={shown.length} total={list.length} noun={t.checks.groups.count} />}>
            <SearchInput
              label={t.checks.groups.search}
              placeholder={t.checks.groups.filterPlaceholder}
              value={filters.q ?? ''}
              onChange={(q) => setFilter('q', q || undefined, { replace: true })}
            />
            {active && <ResetFilters onReset={reset} />}
          </ListToolbar>
        }
        {...view.listProps(total, t.checks.groups.count)}
      />
      {actions.dialogs}
    </>
  );
}

/** GroupDialog creates or edits one monitoring group, with the live match
 * count the spec asks for beside the selector field. */
function GroupDialog({ org, group, onClose }: { org: string; group?: MonitoringGroup; onClose: () => void }) {
  const t = useT();
  const create = useCreateMonitoringGroup(org);
  const update = useUpdateMonitoringGroup(org, group?.id ?? '');
  const [name, setName] = useState(group?.name ?? '');
  const [selector, setSelector] = useState(group?.selector ?? '');
  const [priority, setPriority] = useState(String(group?.priority ?? 0));
  const [error, setError] = useState<string | null>(null);

  async function submit(e: FormEvent) {
    e.preventDefault();
    setError(null);
    try {
      const body = { name: name.trim(), selector: selector.trim(), priority: Number(priority) };
      if (group) await update.mutateAsync(body);
      else await create.mutateAsync(body);
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : t.checks.saveFailed);
    }
  }

  return (
    <Dialog open onClose={onClose} title={group ? t.checks.groups.editTitle(group.name) : t.checks.groups.newTitle} size="wide">
      <form className="flex flex-col gap-3" onSubmit={(e) => void submit(e)}>
        <div className="grid grid-cols-[minmax(0,1fr)_110px] gap-3">
          <div className="flex flex-col gap-1">
            <Label htmlFor="mg-name">{t.checks.name}</Label>
            <Input id="mg-name" value={name} onChange={(e) => setName(e.target.value)} required maxLength={100} />
          </div>
          <div className="flex flex-col gap-1">
            <Label htmlFor="mg-priority">{t.checks.groups.priority}</Label>
            <Input id="mg-priority" type="number" value={priority} onChange={(e) => setPriority(e.target.value)} required />
          </div>
        </div>
        <Label htmlFor="mg-selector">{t.checks.groups.selector}</Label>
        <Input
          id="mg-selector"
          className="font-mono"
          value={selector}
          onChange={(e) => setSelector(e.target.value)}
          placeholder="role = web and host.kind = server"
          aria-describedby="mg-selector-hint"
        />
        <p id="mg-selector-hint" className="text-[11px] text-muted-foreground">
          {t.checks.groups.selectorHint}
        </p>
        <SelectorPreview org={org} selector={selector} groupId={group?.id} />
        {error && (
          <p role="alert" className="text-xs text-[var(--px-crit)]">
            {error}
          </p>
        )}
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" onClick={onClose}>
            {t.common.cancel}
          </Button>
          <Button type="submit" variant="primary" disabled={create.isPending || update.isPending}>
            {t.common.save}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}

/**
 * SelectorPreview resolves what the typed selector currently matches.
 *
 * Two things it deliberately does not do. It does not ask on every
 * keystroke: the field settles for PREVIEW_DEBOUNCE_MS first, and a new
 * group's empty selector is never sent at all (it matches no host). And it
 * does not judge the expression itself — an unparseable selector is
 * reported with the server's own message, which names where the
 * expression went wrong; a second, client-side parser here could only
 * drift from the one that decides.
 *
 * For a saved group (`groupId`) the group's added and excluded hosts are
 * applied (backlog 4.1), so the count is the group's members, and an empty
 * selector is asked too: the added hosts still count.
 *
 * Zero matches is the case this exists for, so it reads as its own
 * sentence in the warning colour rather than as the number 0 in the same
 * type as any other count.
 */
function SelectorPreview({ org, selector, groupId }: { org: string; selector: string; groupId?: string }) {
  const t = useT();
  const trimmed = selector.trim();
  const [debounced, setDebounced] = useState<string | null>(trimmed === '' && !groupId ? null : trimmed);
  useEffect(() => {
    const timer = setTimeout(() => setDebounced(trimmed === '' && !groupId ? null : trimmed), PREVIEW_DEBOUNCE_MS);
    return () => clearTimeout(timer);
  }, [trimmed, groupId]);
  const preview = useMonitoringGroupPreview(org, debounced, groupId);

  if (debounced === null) {
    return <span className="text-[11px] text-muted-foreground">{t.checks.groups.typeSelector}</span>;
  }
  if (preview.isError) {
    return (
      <p role="alert" className="text-xs text-[var(--px-crit)]">
        {preview.error instanceof Error ? preview.error.message : t.checks.groups.resolveFailed}
      </p>
    );
  }
  if (!preview.data) {
    return <span className="text-[11px] text-muted-foreground">{t.checks.matching}</span>;
  }
  const hosts = preview.data.hosts ?? [];
  // For a saved group the count is its members — the selector's matches
  // plus the added hosts minus the excluded ones — so it says so, with the
  // three parts; a new group has only the selector.
  const by = (source: string) => hosts.filter((h) => (h.source ?? 'selector') === source).length;
  const summary = groupId
    ? t.checks.groups.groupMembers(preview.data.count, by('selector'), by('added'), by('excluded'))
    : preview.data.count === 0
      ? t.checks.groups.noMatch
      : t.checks.groups.matches(preview.data.count);
  if (preview.data.count === 0 && hosts.length === 0) {
    return (
      <span data-no-match="true" className="text-xs font-semibold text-[var(--px-warn)]">
        {summary}
      </span>
    );
  }
  return (
    <div className="flex flex-col gap-1.5">
      <span data-no-match={preview.data.count === 0 ? 'true' : undefined} className={preview.data.count === 0 ? 'text-xs font-semibold text-[var(--px-warn)]' : 'text-xs font-semibold text-[var(--px-ok)]'}>
        {summary}
      </span>
      <div className="flex max-h-24 flex-wrap gap-1 overflow-auto">
        {hosts.map((h) => {
          const name = h.monitored ? h.name : t.checks.groups.notMonitored(h.name);
          const source = h.source === 'added' || h.source === 'excluded' ? t.checks.groups.previewSource[h.source] : '';
          return (
            <Tag key={h.id} className={h.source === 'excluded' ? 'line-through' : undefined}>
              {source ? `${name} · ${source}` : name}
            </Tag>
          );
        })}
      </div>
    </div>
  );
}
