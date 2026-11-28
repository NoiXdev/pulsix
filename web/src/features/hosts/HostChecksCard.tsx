import { useMemo } from 'react';
import { Link } from '@tanstack/react-router';
import { Card } from '../../ui/table.tsx';
import { useHostChecks, useHostEffectiveRules, useMonitoringGroups } from '../../api/hooks/useChecks.ts';
import { useCheckPlugins } from '../../api/hooks/useCheckPlugins.ts';
import { useHostAgent } from '../../api/hooks/useAgents.ts';
import { clockSkewLabel, metricKinds } from './hostChecks.ts';
import { HostChecksTable } from './HostChecksTable.tsx';
import { useT } from '../../i18n/useT.ts';
import { useFormat } from '../../i18n/format.ts';
import { recentCheckLoss } from './agentDrops.ts';

export interface HostChecksCardProps {
  org: string;
  hostId: string;
  /** `checks.read` — a viewer's right; without it nothing is requested. */
  canRead: boolean;
  /** `checks.write` — an operator's; it offers the per-value item
   * decisions (the way to the editor is ManageChecksLink's). */
  canWrite: boolean;
  /** A client whose agent is offline (backlog 3.57): the manager keeps its
   * verdicts without judging them, so every one of them would read as a
   * stale verdict and every item as forgettable. The card says why instead,
   * and the rows leave both out. */
  frozen?: boolean;
}

/**
 * HostChecksCard is the host page's monitoring section (v0.3b-1 spec,
 * "Host page, monitoring section"): the checks that actually run here
 * after org → group → host precedence, where each came from, what it last
 * measured, and a graph for the numeric ones.
 *
 * v0.3b-2 adds the rule engine's own verdict per tuple (`stateLabel`) and,
 * beside the Graph button, a "Rules" disclosure that answers "which rule
 * decided THIS value" from the value itself — review round 1's own
 * ruling, after the first version put every tuple's rules in a separate,
 * unfiltered list an operator had to scan instead. Only the one case that
 * disclosure cannot reach — an item-scoped rule whose item this host no
 * longer reports, which therefore has no row here to attach to — lives in
 * EffectiveRulesPanel instead.
 *
 * Three states the server distinguishes and this card must not flatten:
 *
 *  - `monitored: false` is its own state. The effective set does not
 *    depend on the flag — an unmonitored host still resolves to a definite
 *    list — but nothing runs it, so the readings are suppressed and the
 *    card says the host is not being watched. A list of checks with values
 *    beside them would read as live monitoring of a host nobody is
 *    watching.
 *  - A collection error is not a stale number. An error row carries no
 *    reading at all — check_current's own CHECK stores the error with
 *    neither value nor label — so the failure is what there is to render.
 *    What the error must not cost is the graph: the samples behind a
 *    numeric check are still there, and an incident is when they are
 *    worth looking at (see isGraphable).
 *  - `stale` is the server's answer (three of the check's own intervals
 *    without a reading, `internal/api`'s `staleIntervals`). The card
 *    renders the flag and never recomputes the rule: a second
 *    implementation would drift the moment the threshold moved. It does
 *    name the one cause the flag cannot distinguish on its own — a host
 *    clock that disagrees with the manager's, which marks every reading
 *    stale for ever while the agent is healthy (see clockSkewLabel).
 */
export function HostChecksCard({ org, hostId, canRead, canWrite, frozen = false }: HostChecksCardProps) {
  const t = useT();
  const query = useHostChecks(org, hostId, canRead);
  // Read alongside the checks themselves, gated on the same checks.read:
  // this is what makes each value's own "Rules" disclosure possible
  // without a second permission check per row. Not polled — see
  // useHostEffectiveRules' own doc comment.
  const effectiveRules = useHostEffectiveRules(org, hostId, canRead);
  const groups = useMonitoringGroups(org, canRead);
  const effective = effectiveRules.data?.effective ?? [];
  const groupList = groups.data?.groups ?? [];
  // Which metrics have a series is the descriptors' to say (backlog 3.54),
  // so the values wait for them — a graph button that appears a moment
  // later, or vanishes, would read as a glitch. Read once per session; if
  // the read fails, isGraphable falls back to the reading alone.
  const plugins = useCheckPlugins({ enabled: canRead });
  const kinds = useMemo(() => metricKinds(plugins.data), [plugins.data]);
  const pluginsSettled = plugins.isSuccess || plugins.isError;

  const monitored = query.data?.monitored ?? false;
  const checks = query.data?.checks ?? [];
  // Only while the host is monitored: with nothing being measured there
  // are no readings on the card for a clock to have skewed.
  const skew = monitored ? clockSkewLabel(query.data?.clock_offset_seconds, t) : null;
  // The agent's latest loss of check results (backlog 3.27), beside the
  // readings and graphs it left a gap in: the same read the agent card and
  // the header make (cached), and nothing for a host without an agent.
  const fmt = useFormat();
  const agent = useHostAgent(org, hostId, canRead);
  const loss = monitored ? recentCheckLoss(agent.data?.agent.last_check_loss, new Date()) : null;

  return (
    <Card className="p-4">
      {!canRead && <p className="text-xs text-muted-foreground">{t.hosts.checks.noAccess}</p>}
      {canRead && query.isError && (
        <p role="alert" className="text-xs text-destructive">
          {query.error instanceof Error ? query.error.message : t.hosts.checks.readFailed}
        </p>
      )}
      {canRead && !query.isError && (!query.data || !pluginsSettled) && (
        <p className="text-xs text-muted-foreground">{t.common.loading}</p>
      )}

      {canRead && query.data && pluginsSettled && (
        <>
          {!monitored && (
            <p className="mb-3 text-xs text-[var(--px-warn)]">
              {t.hosts.checks.notMonitored}
            </p>
          )}
          {monitored && frozen && (
            <p className="mb-3 text-xs text-muted-foreground">
              {t.hosts.presence.checksFrozen}
            </p>
          )}
          {skew && (
            <p className="mb-3 text-xs text-[var(--px-warn)]">
              {t.hosts.checks.clockSkew(skew)}
            </p>
          )}
          {loss && (
            <p className="mb-3 text-xs text-[var(--px-warn)]">
              {t.hosts.checks.agentLoss(fmt.number(loss.count), fmt.dateTime(loss.oldest), fmt.dateTime(loss.newest))}
            </p>
          )}
          {checks.length === 0 && <p className="text-xs text-muted-foreground">{t.hosts.checks.none}</p>}
          {checks.length > 0 && (
            <HostChecksTable
              org={org}
              hostId={hostId}
              canWrite={canWrite}
              frozen={frozen}
              monitored={monitored}
              checks={checks}
              plugins={plugins.data}
              kinds={kinds}
              effective={effective}
              groups={groupList}
            />
          )}
        </>
      )}
    </Card>
  );
}

/** ManageChecksLink is the way from the host's checks to the editor, for a
 * role with `checks.write`. The host page renders it beside the Checks
 * section's title, which names HostChecksCard. */
export function ManageChecksLink({ org, canWrite }: { org: string; canWrite: boolean }) {
  const t = useT();
  if (!canWrite) return null;
  return (
    <Link to="/o/$org/checks" params={{ org }} className="text-xs text-muted-foreground hover:text-primary">
      {t.hosts.checks.manage}
    </Link>
  );
}
