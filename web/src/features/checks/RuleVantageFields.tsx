import { Label } from '../../ui/label.tsx';
import { Select } from '../../ui/Select.tsx';
import { Switch } from '../../ui/switch.tsx';
import { useT } from '../../i18n/useT.ts';
import { useAgents } from '../../api/hooks/useAgents.ts';
import type { VantageMode } from './ruleVantage.ts';

/**
 * RuleVantageFields is the rule dialog's choice of judging single probing
 * points (backlog 3.77): a switch, then which point — every one, the
 * Pulsix server, or one agent picked by its host. Shown only for a metric
 * whose check can be probed from several places (RuleMetric.per_vantage).
 */
export function RuleVantageFields({
  org,
  perVantage,
  onPerVantageChange,
  mode,
  onModeChange,
  agentHostId,
  agentName,
  onAgentHostChange,
  disabled,
}: {
  org: string;
  perVantage: boolean;
  onPerVantageChange: (next: boolean) => void;
  mode: VantageMode;
  onModeChange: (next: VantageMode) => void;
  agentHostId: string;
  /** The stored agent's host name (RuleDTO.vantage_name), for a stored
   * agent that is not offered any more. */
  agentName?: string;
  onAgentHostChange: (id: string) => void;
  /** A seeded rule's choice is fixed, like its scope. */
  disabled: boolean;
}) {
  const t = useT();
  const text = t.checks.ruleDialog;
  return (
    <div className="flex flex-col gap-2 rounded-md border border-border p-2">
      <div className="flex items-center gap-2 text-xs">
        <Switch id="rule-per-vantage" checked={perVantage} disabled={disabled} onCheckedChange={onPerVantageChange} />
        <label htmlFor="rule-per-vantage">{text.perVantage}</label>
      </div>
      {perVantage && (
        <>
          <p className="text-[11px] text-muted-foreground">{text.perVantageHint}</p>
          <div className="flex flex-col gap-1">
            <Label htmlFor="rule-vantage">{text.vantage}</Label>
            <Select
              id="rule-vantage"
              value={mode}
              onChange={(v) => onModeChange(v as VantageMode)}
              options={[
                { value: 'all', label: text.vantageAll },
                { value: 'manager', label: text.vantageServer },
                { value: 'agent', label: text.vantageAgent },
              ]}
            />
          </div>
          {mode === 'agent' && <RuleVantageAgentPicker org={org} value={agentHostId} name={agentName} onChange={onAgentHostChange} />}
        </>
      )}
    </div>
  );
}

/**
 * RuleVantageAgentPicker offers the agents that can probe (backlog 3.77
 * fix round 1, finding 7): the organization's agents reporting
 * probes_supported — the same flag the probe runner assigns by, false for
 * an agent too old to probe, opted out in its agent.yaml (3.82) or whose
 * agent.yaml is refused. A stored agent no longer offered stays selectable
 * under its name, so opening the dialog never changes the rule.
 */
function RuleVantageAgentPicker({ org, value, name, onChange }: { org: string; value: string; name?: string; onChange: (id: string) => void }) {
  const t = useT();
  const text = t.checks.ruleDialog;
  const agents = useAgents(org);
  const eligible = (agents.data?.agents ?? []).filter((a) => a.probes_supported).sort((a, b) => a.host_name.localeCompare(b.host_name));
  const currentMissing = value !== '' && !eligible.some((a) => a.host_id === value);
  return (
    <div className="flex flex-col gap-1">
      <Label htmlFor="rule-vantage-host">{text.vantageAgentHost}</Label>
      <Select
        id="rule-vantage-host"
        placeholder={text.vantageAgentChoose}
        required
        value={value}
        onChange={onChange}
        options={[
          ...(currentMissing ? [{ value, label: name || t.checks.currentBinding(value.slice(0, 8)) }] : []),
          ...eligible.map((a) => ({ value: a.host_id, label: a.host_name })),
        ]}
      />
      {agents.data && eligible.length === 0 && <span className="text-[11px] text-muted-foreground">{text.vantageNoAgents}</span>}
      {!agents.data && agents.isError && (
        <span role="alert" className="text-[11px] text-destructive">
          {t.checks.hostPicker.loadFailed} {agents.error instanceof Error ? agents.error.message : ''}
        </span>
      )}
    </div>
  );
}
