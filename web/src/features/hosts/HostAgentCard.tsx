import { useId, useState } from 'react';
import { Card } from '../../ui/table.tsx';
import { Pill } from '../../ui/badge.tsx';
import { Button } from '../../ui/button.tsx';
import { useHostAgent } from '../../api/hooks/useAgents.ts';
import { EXPIRY_WARN_DAYS, daysLeft, expiryLabel, seenLabel } from '../workers/expiry.ts';
import { VersionSkewBadge } from '../workers/VersionSkewBadge.tsx';
import { ConfigVersionBadge } from '../agents/ConfigVersionBadge.tsx';
import { AddAgentDialog } from '../agents/AddAgentDialog.tsx';
import { useT } from '../../i18n/useT.ts';
import { useFormat } from '../../i18n/format.ts';
import { useRevokeAgentCommand } from '../agents/useRevokeAgentCommand.ts';

/** HostAgentCard shows the agent running on this host (v0.3a, spec §8):
 * whether it is still reporting, which build it runs, when its
 * certificate expires — and, for an operator, the revoke action. A host
 * without an agent gets the enrolment hint instead: the read answers 404,
 * which is a state to render, not an error. */
export function HostAgentCard({ org, hostId, hostName, zoneId, canWrite, facts }: { org: string; hostId: string; hostName: string; zoneId?: string; canWrite: boolean; facts?: Record<string, unknown> | null }) {
  const t = useT();
  const fmt = useFormat();
  const query = useHostAgent(org, hostId);
  const revoke = useRevokeAgentCommand(org);
  const agent = query.data?.agent;
  const now = new Date();
  const [enrolling, setEnrolling] = useState(false);
  const problemsId = useId();

  async function onRevoke() {
    if (!agent) return;
    await revoke({ host_id: hostId, host_name: agent.host_name }, t.hosts.agent.revoked);
  }

  const expiring = !!agent?.cert_expires_at && daysLeft(agent.cert_expires_at, now) < EXPIRY_WARN_DAYS;
  return (
    <Card className="p-4">
      <div className="mb-3 flex items-center justify-between">
        <h3 className="text-[13px] font-semibold">{t.hosts.agent.title}</h3>
        {agent && <Pill tone={agent.status === 'online' ? 'ok' : 'warn'}>{agent.status in t.agents.status ? t.agents.status[agent.status as keyof typeof t.agents.status] : agent.status}</Pill>}
      </div>
      {!agent && (
        <p className="text-xs text-muted-foreground">
          {t.hosts.agent.none}
        </p>
      )}
      {!agent && canWrite && !query.isPending && (
        <div className="mt-3 flex justify-end">
          <Button type="button" variant="primary" onClick={() => setEnrolling(true)}>
            {t.hosts.agent.enrol}
          </Button>
        </div>
      )}
      {enrolling && <AddAgentDialog org={org} host={{ id: hostId, name: hostName, zoneId }} onClose={() => setEnrolling(false)} />}
      {agent && (
        <div className="flex flex-col gap-2 text-xs">
          <div className="flex justify-between gap-2">
            <span className="text-muted-foreground">{t.hosts.agent.name}</span>
            <span className="truncate font-mono">{agent.agent_name}</span>
          </div>
          <div className="flex justify-between gap-2">
            <span className="text-muted-foreground">{t.agents.columns.lastSeen}</span>
            <span className={agent.status === 'online' ? '' : 'text-[var(--px-warn)]'}>{seenLabel(agent.last_seen, now, t)}</span>
          </div>
          <div className="flex justify-between gap-2">
            <span className="text-muted-foreground">{t.agents.columns.version}</span>
            <span className="flex min-w-0 flex-wrap items-center justify-end gap-x-2 gap-y-1">
              <span className="font-mono">{agent.version || '—'}</span>
              <VersionSkewBadge status={agent.version_status} />
              <ConfigVersionBadge reported={agent.config_version} expected={agent.config_expected} checkedAt={agent.config_checked_at} detail />
            </span>
          </div>
          <div className="flex justify-between gap-2">
            <span className="text-muted-foreground">{t.agents.columns.certificate}</span>
            <span className={expiring ? 'font-semibold text-[var(--px-warn)]' : ''} data-expiring={expiring || undefined}>
              {expiryLabel(agent.cert_expires_at, now, t)}
            </span>
          </div>
          {/* Backlog 3.82: whether the agent is a vantage point for other
              hosts' synthetic checks at all. "No" covers an agent too old
              to probe, one whose agent.yaml turns it off and one whose
              agent.yaml is refused (probing stays off until it is fixed). */}
          <div className="flex justify-between gap-2">
            <span className="text-muted-foreground">{t.hosts.agent.probes}</span>
            <span className="text-right">{agent.probes_supported ? t.hosts.agent.probesOn : t.hosts.agent.probesOff}</span>
          </div>
          {/* Backlog 3.137c: a Mac agent reports whether its own binary sits
              where only root can change it; one still running from
              /usr/local/bin (which an admin user can own) is not, until the
              install command is run again. */}
          {facts?.agent_binary_root_only === 'false' && (
            <p role="alert" className="font-semibold text-[var(--px-warn)]">{t.hosts.agent.binaryUnsafe}</p>
          )}
          {/* Backlog 3.132: whether the agent's local status page is on and
              where. Nothing for an agent that never reported it (too old,
              or no heartbeat yet); never the address, port or token. */}
          {agent.status_page != null && (
            <div className="flex justify-between gap-2">
              <span className="text-muted-foreground">{t.hosts.agent.statusPage}</span>
              <span className="text-right">{t.hosts.agent.statusPageModes[agent.status_page]}</span>
            </div>
          )}
          {/* Backlog 3.27: what the agent dropped from its disconnect
              buffers since it started. Absent is "not reported" (an agent
              too old to count, or no heartbeat yet), never zero; a restart
              shows as a later start with the counts begun again. */}
          <div className="flex justify-between gap-2">
            <span className="shrink-0 text-muted-foreground">{t.hosts.agent.drops}</span>
            {!agent.result_drops && <span className="text-right text-muted-foreground">{t.hosts.agent.dropsUnknown}</span>}
            {agent.result_drops && agent.result_drops.check_results + agent.result_drops.probe_results === 0 && (
              <span className="text-right">{t.hosts.agent.dropsNone(fmt.dateTime(agent.result_drops.since))}</span>
            )}
            {agent.result_drops && agent.result_drops.check_results + agent.result_drops.probe_results > 0 && (
              <span className="text-right text-[var(--px-warn)]" data-dropped>
                {t.hosts.agent.dropsSome(
                  fmt.number(agent.result_drops.check_results),
                  fmt.number(agent.result_drops.probe_results),
                  fmt.dateTime(agent.result_drops.since),
                )}
              </span>
            )}
          </div>
          <div className="flex flex-col gap-1">
            <div className="flex justify-between gap-2">
              <span className="text-muted-foreground">{t.hosts.agent.secrets}</span>
              {agent.secrets_state === 'absent' && <span>{t.hosts.agent.secretsAbsent}</span>}
              {agent.secrets_state === 'ok' && <span>{t.hosts.agent.secretsOk((agent.secret_names ?? []).length)}</span>}
            </div>
            {agent.secrets_state === 'ok' && (agent.secret_names ?? []).length > 0 && (
              <ul className="flex flex-wrap justify-end gap-1">
                {(agent.secret_names ?? []).map((n) => (
                  <li key={n} className="font-mono text-[11px] break-all text-muted-foreground">{n}</li>
                ))}
              </ul>
            )}
            {agent.secrets_state != null && agent.secrets_state !== 'ok' && agent.secrets_state !== 'absent' && (
              <p role="alert" className="wrap-anywhere text-[var(--px-warn)]">{agent.secrets_state}</p>
            )}
            {agent.secrets_state == null && <p className="text-muted-foreground">{t.hosts.agent.secretsUnknown}</p>}
          </div>
          {/* Backlog 3.5a: why checks defined in agent.yaml do not run, one
              line each as the agent reported them. Nothing for none, and
              nothing for null either — an agent older than agent.yaml, or
              one that has not sent a heartbeat, is the secrets' "unknown"
              above already. */}
          {(agent.local_check_problems ?? []).length > 0 && (
            <div className="flex flex-col gap-1">
              <span id={problemsId} className="text-muted-foreground">{t.hosts.agent.localCheckProblems}</span>
              <ul aria-labelledby={problemsId} className="flex flex-col gap-1">
                {(agent.local_check_problems ?? []).map((p, i) => (
                  <li key={i} className="wrap-anywhere text-[var(--px-warn)]">{p}</li>
                ))}
              </ul>
            </div>
          )}
          {canWrite && (
            <div className="mt-1 flex justify-end">
              <Button type="button" variant="destructive" aria-label={t.agents.revokeLabel(agent.host_name)} onClick={() => void onRevoke()}>
                {t.agents.revoke}
              </Button>
            </div>
          )}
        </div>
      )}
    </Card>
  );
}
