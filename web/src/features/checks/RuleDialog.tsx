import { useCallback, useState, type FormEvent } from 'react';
import { Dialog } from '../../ui/dialog.tsx';
import { Button } from '../../ui/button.tsx';
import { Input } from '../../ui/input.tsx';
import { Label } from '../../ui/label.tsx';
import { Select } from '../../ui/Select.tsx';
import { Switch } from '../../ui/switch.tsx';
import { useT } from '../../i18n/useT.ts';
import { useHostChecks } from '../../api/hooks/useChecks.ts';
import { useCheckRule, useCreateRule, useUpdateRule } from '../../api/hooks/useRules.ts';
import { RuleForm } from './RuleForm.tsx';
import { RuleCheckPicker, RuleHostPicker, RuleItemPicker } from './RulePickers.tsx';
import { defaultOpFor, lines } from './ruleDialogText.ts';
import { RuleExpression } from './RuleExpression.tsx';
import { RuleVantageFields } from './RuleVantageFields.tsx';
import { RuleConflicts } from './RuleConflicts.tsx';
import { pathLabel } from './groupTree.ts';
import { vantageBody, vantageModeOf, type VantageMode } from './ruleVantage.ts';
import type { MonitoringGroup, Rule, RuleFormValue, RuleInput, RuleMetric, RuleScope } from '../../api/types.ts';
import { useConfirm } from '../../ui/confirmContext.ts';

// Still used by RuleHostPicker's own search <input> below, which stays a
// plain text field rather than becoming a Select.
export interface RuleDialogProps {
  org: string;
  /** The rule being edited; undefined creates one. */
  rule?: Rule;
  /** The metric catalogue GET /rules/metrics serves — the only honest
   * source for the picker, and for telling a numeric metric from a
   * discrete one. */
  metrics: RuleMetric[];
  /** The organization's monitoring groups, for a group-scoped rule's
   * target. */
  groups: MonitoringGroup[];
  onClose: () => void;
}

/**
 * RuleDialog creates or edits a rule, in whichever mode it already carries.
 *
 * A seeded rule (origin "seed") keeps its metric, scope and severity fixed
 * — the server refuses a change to any of the three (internal/rules
 * Service.Update) — so this dialog disables exactly those three fields and
 * leaves everything else editable: the threshold (RuleForm), the clear
 * condition, the duration and the enabled flag. It also has no mode
 * switch: converting a seeded default into a free-form expression is not a
 * "threshold" edit, so that door stays closed for a seeded row entirely.
 *
 * The mode switch itself only ever runs forward through a confirmation
 * (form → expression), and through a second one naming the clear condition
 * by value when the rule has one: the grammar cannot express a clear
 * condition, so converting deletes it, and that is a change to what the
 * rule DOES rather than only to how it is edited.
 *
 * Nothing in this dialog decodes an edited expression
 * back into form fields — the fields the form editor showed before the
 * switch simply stay held in state, untouched, so "switch back to form"
 * is a plain mode flip, not an attempt to parse whatever has since been
 * typed (which would mean duplicating internal/rules' own parser here and
 * drifting from it). That "way back" is offered only while the live
 * validate result on the current expression still reports form_ready —
 * once the expression leaves the form's subset, the button disappears
 * rather than silently discarding whatever the operator typed.
 */
export function RuleDialog({ org, rule, metrics, groups, onClose }: RuleDialogProps) {
  const t = useT();
  const ask = useConfirm();
  const editing = !!rule;
  const seeded = editing && rule.origin === 'seed';
  const create = useCreateRule(org);
  const update = useUpdateRule(org, rule?.id ?? '');
  const checkRule = useCheckRule(org);

  const [name, setName] = useState(rule?.name ?? '');
  const [enabled, setEnabled] = useState(rule?.enabled ?? true);
  const [scope, setScope] = useState<RuleScope>(rule?.scope ?? 'org');
  const [groupId, setGroupId] = useState(rule?.group_id ?? groups[0]?.id ?? '');
  const [hostId, setHostId] = useState(rule?.host_id ?? '');
  const [item, setItem] = useState(rule?.item ?? '');
  const [metric, setMetric] = useState(rule?.metric ?? metrics[0]?.name ?? '');
  // The check an item rule judges, as the operator chose it; '' means
  // "not chosen yet" and RuleCheckPicker resolves it (the plugin's key when
  // the host runs it, else the host's first check of that plugin). An
  // edited rule without item_check_key judges the plugin's key, so that is
  // made explicit here rather than left to the picker's fallback.
  const [itemCheckKey, setItemCheckKey] = useState(
    rule ? (rule.item_check_key ?? (rule.scope === 'item' ? rule.check_key : '')) : '',
  );
  // Backlog 3.77: a rule on single probing points.
  const [perVantage, setPerVantage] = useState(rule?.per_vantage ?? false);
  const [vantageMode, setVantageMode] = useState<VantageMode>(vantageModeOf(rule?.vantage));
  const [vantageHost, setVantageHost] = useState(vantageModeOf(rule?.vantage) === 'agent' ? (rule?.vantage ?? '') : '');
  const [severity, setSeverity] = useState<Rule['severity']>(rule?.severity ?? 'warn');
  const [forSeconds, setForSeconds] = useState(String(rule?.for_seconds ?? 0));
  const [mode, setMode] = useState<Rule['mode']>(rule?.mode ?? 'form');
  const [warned, setWarned] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const pluginKey = metrics.find((m) => m.name === metric)?.check_key;
  // The host's checks that run the metric's plugin — each can carry its
  // own items and its own rules, whatever its key.
  const hostChecks = useHostChecks(org, hostId, scope === 'item');
  const pluginCheckKeys = (hostChecks.data?.checks ?? []).filter((c) => c.plugin === pluginKey).map((c) => c.key);
  const defaultCheckKey = pluginKey === undefined || pluginCheckKeys.length === 0 || pluginCheckKeys.includes(pluginKey) ? pluginKey ?? '' : pluginCheckKeys[0]!;
  const effectiveCheckKey = itemCheckKey || defaultCheckKey;
  const kind = metrics.find((m) => m.name === metric)?.kind ?? 'numeric';
  // While the metric catalogue is unknown (loading, or its read failed) the
  // stored rule's own choice stands: saving an edit then must not turn a
  // per-vantage rule into a combined one (backlog 3.77 fix round 1).
  const vantageCapable = metrics.find((m) => m.name === metric)?.per_vantage ?? rule?.per_vantage ?? false;

  const initialForm = rule?.form;
  const [op, setOp] = useState(initialForm?.op ?? defaultOpFor(kind));
  const [value, setValue] = useState(initialForm?.value !== undefined ? String(initialForm.value) : '');
  const [labels, setLabels] = useState((initialForm?.labels ?? []).join('\n'));
  const [clearOp, setClearOp] = useState(initialForm?.clear_op ?? '');
  const [clearValue, setClearValue] = useState(initialForm?.clear_value !== undefined ? String(initialForm.clear_value) : '');

  const [expression, setExpression] = useState(rule?.expression ?? '');
  const [expressionOk, setExpressionOk] = useState(false);
  const [formReady, setFormReady] = useState(false);
  const onExpressionValidChange = useCallback((ok: boolean, ready: boolean) => {
    setExpressionOk(ok);
    setFormReady(ready);
  }, []);

  function onMetricChange(next: string) {
    setMetric(next);
    setItemCheckKey('');
    if (metrics.find((m) => m.name === next)?.per_vantage === false) setPerVantage(false);
    const nextKind = metrics.find((m) => m.name === next)?.kind ?? 'numeric';
    setOp(defaultOpFor(nextKind));
    setValue('');
    setLabels('');
    setClearOp('');
    setClearValue('');
  }

  /** A discrete metric's label field changes shape with its operator — one
   * line for "==" / "!=", several for "in" — so switching between them
   * clears whatever was typed rather than carrying stale text across into
   * a field of a different shape (a leftover multi-line list sitting in
   * the single-label input, embedded newline and all). A numeric metric's
   * value is untouched by its own operator changing: "> 90" to "< 90"
   * has every reason to keep the same threshold. */
  function onOpChange(next: string) {
    setOp(next);
    if (kind === 'discrete') setLabels('');
  }

  function onHostChange(next: string) {
    setHostId(next);
    setItemCheckKey('');
  }

  function onScopeChange(next: RuleScope) {
    setScope(next);
    if (next !== 'item') setItemCheckKey('');
  }

  function formBody(): RuleFormValue {
    if (kind === 'discrete') {
      return { metric, op, labels: op === 'in' ? lines(labels) : labels.trim() ? [labels.trim()] : [] };
    }
    return { metric, op, value: Number(value), ...(clearOp ? { clear_op: clearOp, clear_value: Number(clearValue) } : {}) };
  }

  function commonBody(): Omit<RuleInput, 'mode' | 'form' | 'expression'> {
    return {
      name: name.trim(),
      enabled,
      scope,
      ...(scope === 'group' ? { group_id: groupId } : {}),
      ...(scope === 'host' || scope === 'item' ? { host_id: hostId } : {}),
      ...(scope === 'item' ? { item: item.trim(), ...(effectiveCheckKey ? { item_check_key: effectiveCheckKey } : {}) } : {}),
      metric,
      severity,
      for_seconds: Number(forSeconds),
      ...vantageBody(perVantage && vantageCapable, vantageMode, vantageHost),
    };
  }

  function body(): RuleInput {
    const common = commonBody();
    return mode === 'form' ? { ...common, mode: 'form', form: formBody() } : { ...common, mode: 'expression', expression };
  }

  async function submit(e: FormEvent) {
    e.preventDefault();
    setError(null);
    try {
      if (editing) await update.mutateAsync(body());
      else await create.mutateAsync(body());
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : t.checks.saveFailed);
    }
  }

  async function switchToExpression() {
    if (!warned) {
      if (!(await ask({ message: t.checks.ruleDialog.confirmSwitch }))) return;
      setWarned(true);
    }
    // Only a numeric metric can carry one: formBody puts clear_op/
    // clear_value on the body for the numeric shape alone.
    if (kind !== 'discrete' && clearOp !== '' && !(await ask({ message: t.checks.ruleDialog.confirmDropClear(clearOp, clearValue) }))) return;
    try {
      const checked = await checkRule.mutateAsync({ ...commonBody(), mode: 'form', form: formBody() });
      setExpression(checked.source ?? '');
    } catch {
      // Whatever is wrong will show up the moment the expression editor's
      // own debounced validate runs next — the switch itself must not
      // silently fail closed and leave the dialog stuck.
      setExpression('');
    }
    setMode('expression');
  }

  const currentGroupMissing = groupId !== '' && !groups.some((g) => g.id === groupId);
  const title = editing ? t.checks.ruleDialog.editTitle(rule.name) : t.checks.ruleDialog.newTitle;
  const saveDisabled = create.isPending || update.isPending || (mode === 'expression' && !expressionOk);

  return (
    <Dialog open onClose={onClose} title={title} size="wide">
      <form className="flex flex-col gap-3" onSubmit={(e) => void submit(e)}>
        <div className="flex flex-col gap-1">
          <Label htmlFor="rule-name">{t.checks.name}</Label>
          <Input id="rule-name" value={name} required maxLength={100} onChange={(e) => setName(e.target.value)} />
        </div>
        <div className="grid grid-cols-3 gap-3">
          <div className="flex flex-col gap-1">
            <Label htmlFor="rule-metric">{t.checks.ruleDialog.metric}</Label>
            <Select
              id="rule-metric"
              value={metric}
              disabled={seeded}
              onChange={onMetricChange}
              // No hint here: the metric catalogue has no name besides this
              // one (RuleMetricDTO carries only `name` and `check_key`), and
              // check_key only names the check the metric comes from
              // ("cpu" for "cpu.used_pct", "memory" for "mem.used_pct",
              // "network" for "net.rx_bytes_per_s") — decoration, not
              // disambiguation, since metric names are unique, so no two
              // rows ever read the same (Move 2 only adds a hint where they
              // could).
              options={metrics.map((m) => ({ value: m.name, label: m.name }))}
            />
          </div>
          <div className="flex flex-col gap-1">
            <Label htmlFor="rule-severity">{t.checks.ruleDialog.severity}</Label>
            <Select
              id="rule-severity"
              value={severity}
              disabled={seeded}
              onChange={(v) => setSeverity(v as Rule['severity'])}
              options={[
                { value: 'warn', label: t.checks.ruleDialog.severityWarn },
                { value: 'crit', label: t.checks.ruleDialog.severityCrit },
              ]}
            />
          </div>
          <div className="flex flex-col gap-1">
            <Label htmlFor="rule-for">{t.checks.ruleDialog.forSeconds}</Label>
            <Input id="rule-for" type="number" min={0} max={86400} required value={forSeconds} onChange={(e) => setForSeconds(e.target.value)} />
          </div>
        </div>
        {seeded && (
          <p className="text-[11px] text-muted-foreground">{t.checks.ruleDialog.seededNote}</p>
        )}
        <div className="flex flex-col gap-1">
          <Label htmlFor="rule-scope">{t.checks.appliesTo}</Label>
          <Select
            id="rule-scope"
            value={scope}
            disabled={seeded}
            onChange={(v) => onScopeChange(v as RuleScope)}
            options={[
              { value: 'org', label: t.checks.scope.org },
              { value: 'group', label: groups.length === 0 ? t.checks.scope.groupNone : t.checks.scope.group, disabled: groups.length === 0 },
              { value: 'host', label: t.checks.scope.host },
              { value: 'item', label: t.checks.scope.item },
            ]}
          />
        </div>
        {scope === 'group' && (
          <div className="flex flex-col gap-1">
            <Label htmlFor="rule-group">{t.checks.monitoringGroup}</Label>
            <Select
              id="rule-group"
              placeholder={t.checks.chooseGroup}
              required
              value={groupId}
              onChange={setGroupId}
              options={[
                // The rule's own binding, when the loaded list does not
                // contain it — a failed GET /monitoring-groups is enough to
                // empty that list, and without this option Select would
                // fall back to "<id> (unavailable)" (the same review finding
                // CheckDialog's own group select fixed).
                ...(currentGroupMissing ? [{ value: groupId, label: t.checks.groupCurrent(groupId) }] : []),
                ...groups.map((g) => ({ value: g.id, label: g.path ? pathLabel(g) : g.name })),
              ]}
            />
            {/* Backlog 4.1b: where this saved group rule is in a conflict. */}
            {rule && rule.scope === 'group' && rule.group_id === groupId && <RuleConflicts org={org} ruleId={rule.id} />}
          </div>
        )}
        {(scope === 'host' || scope === 'item') && <RuleHostPicker org={org} value={hostId} onChange={onHostChange} />}
        {scope === 'item' && (
          <RuleCheckPicker keys={pluginCheckKeys} value={effectiveCheckKey} onChange={setItemCheckKey} />
        )}
        {scope === 'item' && <RuleItemPicker org={org} hostId={hostId} checkKey={effectiveCheckKey} value={item} onChange={setItem} />}
        {vantageCapable && (
          <RuleVantageFields
            org={org}
            perVantage={perVantage}
            onPerVantageChange={setPerVantage}
            mode={vantageMode}
            onModeChange={setVantageMode}
            agentHostId={vantageHost}
            agentName={rule?.vantage === vantageHost ? rule?.vantage_name : undefined}
            onAgentHostChange={setVantageHost}
            disabled={seeded}
          />
        )}
        {mode === 'form' ? (
          <RuleForm
            kind={kind}
            op={op}
            onOpChange={onOpChange}
            value={value}
            onValueChange={setValue}
            labels={labels}
            onLabelsChange={setLabels}
            clearOp={clearOp}
            onClearOpChange={setClearOp}
            clearValue={clearValue}
            onClearValueChange={setClearValue}
          />
        ) : (
          <RuleExpression org={org} value={expression} onChange={setExpression} base={commonBody()} onValidChange={onExpressionValidChange} />
        )}
        {!seeded && mode === 'form' && (
          <Button type="button" variant="ghost" className="self-start" onClick={() => void switchToExpression()}>
            {t.checks.ruleDialog.toExpression}
          </Button>
        )}
        {!seeded && mode === 'expression' && formReady && (
          <Button type="button" variant="ghost" className="self-start" onClick={() => setMode('form')}>
            {t.checks.ruleDialog.toForm}
          </Button>
        )}
        <div className="flex items-center gap-2 text-xs">
          <Switch id="rule-enabled" checked={enabled} onCheckedChange={setEnabled} />
          <label htmlFor="rule-enabled">{t.checks.enabledField}</label>
        </div>
        {error && (
          <p role="alert" className="text-xs text-[var(--px-crit)]">
            {error}
          </p>
        )}
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" onClick={onClose}>
            {t.common.cancel}
          </Button>
          <Button type="submit" variant="primary" disabled={saveDisabled}>
            {t.common.save}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}
