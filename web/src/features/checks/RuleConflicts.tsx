import { Pill } from '../../ui/badge.tsx';
import { useRuleConflicts } from '../../api/hooks/useChecks.ts';
import { useT } from '../../i18n/useT.ts';

/**
 * RuleConflicts lists, for a saved group rule, the hosts where it ties
 * with a different rule of a group of equal priority, so the older group
 * wins only by age (backlog 4.1b). It asks on demand — the answer resolves
 * the rule on every host of its group — which is why the rule list itself
 * carries no conflict marker.
 */
export function RuleConflicts({ org, ruleId }: { org: string; ruleId: string }) {
  const t = useT();
  const c = t.checks.rules.conflicts;
  const query = useRuleConflicts(org, ruleId);
  if (query.isPending) return <p className="text-[11px] text-muted-foreground">{c.loading}</p>;
  if (query.isError) return <p className="text-[11px] text-muted-foreground">{c.failed}</p>;
  const hosts = query.data?.hosts ?? [];
  if (hosts.length === 0) return <p className="text-[11px] text-muted-foreground">{c.none}</p>;
  return (
    <div className="flex flex-col gap-1" data-rule-conflicts>
      <span className="flex items-center gap-1.5 text-xs">
        <Pill tone="warn">{c.badge}</Pill>
        {c.title(hosts.length)}
      </span>
      <p className="text-[11px] text-muted-foreground">{c.hint}</p>
      <ul className="flex max-h-32 flex-col gap-0.5 overflow-auto text-[11px]">
        {hosts.map((h) => (
          <li key={h.id}>
            {c.host(
              h.name,
              (h.with ?? [])
                .filter((r) => r.rule_id !== ruleId)
                .map((r) => (r.group_path ?? []).join(' / '))
                .join(', '),
            )}
          </li>
        ))}
      </ul>
    </div>
  );
}
