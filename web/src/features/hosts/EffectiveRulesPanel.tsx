import { Card } from '../../ui/table.tsx';
import { Pill, Tag } from '../../ui/badge.tsx';
import { useHostEffectiveRules, useMonitoringGroups } from '../../api/hooks/useChecks.ts';
import { useHostItems } from '../../api/hooks/useItems.ts';
import type { EffectiveRule, GroupRuleRef, Item, MonitoringGroup, Rule, SwitchedOffRule } from '../../api/types.ts';
import { pathLabel } from '../checks/groupTree.ts';
import type { Messages } from '../../i18n/types.ts';
import { useFormat } from '../../i18n/format.ts';
import { useT } from '../../i18n/useT.ts';

export interface EffectiveRulesPanelProps {
  org: string;
  hostId: string;
  /** `checks.read` — same gate as HostChecksCard and RulesPage: what
   * decides a host's state is part of operating that host, not a separate
   * concern with its own permission. */
  canRead: boolean;
}

/**
 * EffectiveRulesPanel is the host page's small remainder view for the
 * effective-rules endpoint (v0.3b-2 spec, "Host page, effective rules
 * panel"): rules that target an item this host no longer reports.
 *
 * Review finding (round 1): the panel originally repeated EVERY tuple the
 * endpoint returns, observed or not. That duplicated HostChecksCard's own
 * per-row "Rules" disclosure (see ValueRow there, which renders exactly
 * this file's `EffectiveRuleEntries` for the tuple the operator is already
 * looking at) for the common case — a host with several checks made this
 * panel a long list to scan for the one rule that mattered, instead of a
 * click on the value already on screen.
 *
 * What survives here is the one case a per-row control genuinely cannot
 * reach: internal/rules.Resolve's own doc comment says an item-scoped
 * rule "always produces an Effective for the tuple it names, even when
 * that tuple is not in host.Tuples" — `Observed: false`. HostChecksCard's
 * values only ever list items the host CURRENTLY reports, so a rule
 * targeting a vanished mount has no `ValueRow` to attach a disclosure to
 * at all. This panel is where that rule is still visible, rather than
 * silently missing from the whole page.
 */
export function EffectiveRulesPanel({ org, hostId, canRead }: EffectiveRulesPanelProps) {
  const t = useT();
  const query = useHostEffectiveRules(org, hostId, canRead);
  const groups = useMonitoringGroups(org, canRead);
  // v0.3b-3: this host's discovered items, looked up per unobserved entry
  // below for its own last-reported date (see notObservedLabel). This
  // panel is the only consumer of GET /hosts/{id}/items on the host page
  // — HostChecksCard's rows take `ignored` and `decided_by` off their own
  // value instead (see useHostItems' doc comment for why that read must
  // not come back).
  const items = useHostItems(org, hostId, canRead);

  const groupList = groups.data?.groups ?? [];
  const itemList = items.data?.items ?? [];
  // Observed entries are HostChecksCard's own disclosure's job — see the
  // module doc above. Only the remainder belongs on this page twice.
  const notObserved = (query.data?.effective ?? []).filter((e) => !e.observed);
  // Backlog 4.1b: a tuple a child group's disabled rule switched off, with
  // no other rule deciding it, has no row of its own anywhere else.
  const switchedOff = query.data?.switched_off ?? [];

  return (
    <Card className="p-4">
      <h3 className="mb-3 text-[13px] font-semibold">{t.hosts.rules.title}</h3>

      {!canRead && <p className="text-xs text-muted-foreground">{t.hosts.rules.noAccess}</p>}
      {canRead && query.isError && (
        <p role="alert" className="text-xs text-destructive">
          {query.error instanceof Error ? query.error.message : t.hosts.rules.readFailed}
        </p>
      )}
      {canRead && !query.data && !query.isError && <p className="text-xs text-muted-foreground">{t.common.loading}</p>}
      {canRead && query.data && notObserved.length === 0 && switchedOff.length === 0 && (
        <p className="text-xs text-muted-foreground">{t.hosts.rules.none}</p>
      )}
      {canRead && query.data && notObserved.length > 0 && (
        <EffectiveRuleEntries entries={notObserved} groups={groupList} items={itemList} />
      )}
      {canRead && switchedOff.length > 0 && <SwitchedOffList entries={switchedOff} />}
    </Card>
  );
}

/** tupleLabel names a tuple the way HostChecksCard's own metricLabel does:
 * the item first when there is one, the metric alone for a whole-host
 * reading, and the check key in parentheses when it differs from the
 * winner rule's own check_key. */
function tupleLabel(e: EffectiveRule): string {
  const label = e.item ? `${e.item} ${e.metric}` : e.metric;
  // An item rule can name a check other than its metric's plugin key;
  // say which, as RuleRow does.
  return e.check_key !== e.winner.check_key ? `${label} (${e.check_key})` : label;
}

/** originChip renders a rule's scope as the provenance the spec asks for
 * (Org / Group *path* / Host / Item) — never the raw id the DTO carries,
 * mirroring RulesPage's own RuleTarget. A nested group is named by its
 * path, "Linux / Build" (backlog 4.1b). */
function originChip(rule: Rule, groups: MonitoringGroup[], t: Messages): string {
  if (rule.scope === 'group') {
    const group = groups.find((g) => g.id === rule.group_id);
    return t.hosts.rules.originGroup(group ? pathLabel(group) : (rule.group_id?.slice(0, 8) ?? '?'));
  }
  if (rule.scope === 'host') return t.hosts.rules.originHost;
  if (rule.scope === 'item') return t.hosts.rules.originItem;
  return t.hosts.rules.originOrg;
}

export interface EffectiveRuleEntriesProps {
  entries: EffectiveRule[];
  groups: MonitoringGroup[];
  /** False from HostChecksCard's own per-row disclosure, where the
   * `ValueRow` above the list already names the tuple — repeating it here
   * would say the same thing twice in the same glance. True (the default)
   * for EffectiveRulesPanel's own remainder list, which is not anchored to
   * any row and has to name what each entry is about. */
  showTuple?: boolean;
  /** This host's discovered items (v0.3b-3), for dating an unobserved
   * entry's own "no longer observed" label — see notObservedLabel.
   * Omitted (defaulting to none) by HostChecksCard's own per-row
   * disclosure: every entry it renders is observed, by this module's own
   * construction (see the module doc above), so the date never applies
   * there and nothing needs to fetch the list a second time for it. */
  items?: Item[];
}

/** EffectiveRuleEntries renders one or more (tuple, severity) verdicts —
 * exported so HostChecksCard's `ValueRow` can show exactly this rendering
 * for the tuple it already displays, rather than a second implementation
 * that could drift from this one. */
export function EffectiveRuleEntries({ entries, groups, showTuple = true, items = [] }: EffectiveRuleEntriesProps) {
  return (
    <ul className="flex flex-col gap-3">
      {entries.map((e) => (
        <EffectiveRuleRow
          key={`${e.check_key}:${e.item ?? ''}:${e.metric}:${e.severity}`}
          entry={e}
          groups={groups}
          showTuple={showTuple}
          items={items}
        />
      ))}
    </ul>
  );
}

/** notObservedLabel names the "no longer observed" marker, dated when
 * GET /hosts/{id}/items knows this item's own last-reported moment —
 * "not reported since 14 February" is actionable where the bare label is
 * not (v0.3b-3 spec). `item` is the matching ItemDTO, when one has been
 * discovered yet; falling back to the bare label rather than inventing a
 * date is the honest answer for the gap between a rule naming an item and
 * the next evaluation tick discovering it (review focus 2 of this
 * milestone, "a decision that predates its item" — the same gap). */
function notObservedLabel(item: Item | undefined, t: Messages, date: (d: string) => string): string {
  if (item?.last_seen) return t.hosts.rules.notReportedSince(date(item.last_seen));
  return t.hosts.rules.noLongerObserved;
}

function EffectiveRuleRow({
  entry,
  groups,
  showTuple,
  items,
}: {
  entry: EffectiveRule;
  groups: MonitoringGroup[];
  showTuple: boolean;
  items: Item[];
}) {
  const t = useT();
  const fmt = useFormat();
  const shadowed = entry.shadowed ?? [];
  // Only ever looked up for an unobserved entry — see notObservedLabel's
  // own doc comment for why a miss here (nothing discovered yet) is an
  // expected case, not a bug.
  const itemInfo = !entry.observed ? items.find((it) => it.check_key === entry.check_key && it.item === (entry.item ?? '')) : undefined;
  return (
    <li className="rounded-md border border-border p-3">
      <div className="flex flex-wrap items-center gap-2">
        {showTuple && <h4 className="font-mono text-[13px] text-foreground">{tupleLabel(entry)}</h4>}
        <Pill tone={entry.severity === 'crit' ? 'crit' : 'warn'}>{entry.severity === 'crit' ? t.hosts.state.crit : t.hosts.state.warn}</Pill>
        <Tag>{originChip(entry.winner, groups, t)}</Tag>
        <span className="text-[13px] text-foreground">{entry.winner.name}</span>
        {!entry.observed && <Pill tone="unknown">{notObservedLabel(itemInfo, t, (d) => fmt.date(d))}</Pill>}
      </div>
      <p className="mt-1 font-mono text-[11px] text-muted-foreground">{entry.winner.source}</p>
      <GroupOrigin entry={entry} />
      {shadowed.length > 0 && (
        <details className="mt-2">
          <summary className="cursor-pointer text-[11px] text-muted-foreground">
            {t.hosts.rules.shadowed(shadowed.length)}
          </summary>
          <ul className="mt-1.5 flex flex-col gap-1.5 border-l border-border pl-3">
            {shadowed.map((r) => (
              <li key={r.id} className="flex flex-wrap items-center gap-2 text-[11px] text-muted-foreground">
                <Tag>{originChip(r, groups, t)}</Tag>
                <span>{r.name}</span>
                <span className="font-mono">{r.source}</span>
              </li>
            ))}
          </ul>
        </details>
      )}
    </li>
  );
}

/** refPaths names group rules by their groups' paths, once each. */
function refPaths(refs: GroupRuleRef[] | null | undefined): string {
  return [...new Set((refs ?? []).map((r) => (r.group_path ?? []).join(' / ')))].join(', ');
}

/**
 * GroupOrigin says what nesting did to an entry (backlog 4.1b): the
 * ancestor groups' rules its group overrode, the child group rules that
 * switched the group layer off, and a conflict between groups of equal
 * priority holding different rules, naming each of them.
 */
function GroupOrigin({ entry }: { entry: EffectiveRule }) {
  const t = useT();
  const r = t.hosts.rules;
  const overrides = entry.overrides ?? [];
  const conflict = entry.conflict ?? [];
  const off = entry.switched_off_by ?? [];
  if (overrides.length === 0 && conflict.length === 0 && off.length === 0) return null;
  return (
    <div className="mt-1.5 flex flex-col gap-1 text-[11px] text-muted-foreground">
      {overrides.length > 0 && off.length === 0 && <span>{r.overrides(refPaths(overrides))}</span>}
      {off.length > 0 && <span>{r.switchedOffBy(refPaths(off))}</span>}
      {conflict.length > 1 && (
        <span className="flex flex-wrap items-center gap-1.5" data-conflict>
          <span title={r.conflictHint}>
            <Pill tone="warn">{r.conflict}</Pill>
          </span>
          <span>{r.tiedWith(conflict.slice(1).map((c) => `${(c.group_path ?? []).join(' / ')} (${c.expression})`).join(', '))}</span>
        </span>
      )}
    </div>
  );
}

/** SwitchedOffList names the tuples a child group's disabled rule switched
 * off, with no other rule deciding them (backlog 4.1b). */
function SwitchedOffList({ entries }: { entries: SwitchedOffRule[] }) {
  const t = useT();
  return (
    <div className="mt-3">
      <h4 className="mb-1.5 text-[12px] font-semibold">{t.hosts.rules.switchedOffTitle}</h4>
      <ul className="flex flex-col gap-1 text-[11px] text-muted-foreground">
        {entries.map((o) => {
          const tuple = `${o.item ? `${o.item} ${o.metric}` : o.metric} ${o.severity}`;
          return <li key={`${o.check_key}:${o.item ?? ''}:${o.metric}:${o.severity}`}>{t.hosts.rules.switchedOffEntry(tuple, refPaths(o.by))}</li>;
        })}
      </ul>
    </div>
  );
}
