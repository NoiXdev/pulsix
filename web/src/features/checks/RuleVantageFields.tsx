import { Label } from '../../ui/label.tsx';
import { Select } from '../../ui/Select.tsx';
import { Switch } from '../../ui/switch.tsx';
import { useT } from '../../i18n/useT.ts';
import { RuleHostPicker } from './RulePickers.tsx';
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
  onAgentHostChange,
  disabled,
}: {
  org: string;
  perVantage: boolean;
  onPerVantageChange: (next: boolean) => void;
  mode: VantageMode;
  onModeChange: (next: VantageMode) => void;
  agentHostId: string;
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
          {mode === 'agent' && (
            <RuleHostPicker org={org} id="rule-vantage-host" label={text.vantageAgentHost} value={agentHostId} onChange={onAgentHostChange} />
          )}
        </>
      )}
    </div>
  );
}
