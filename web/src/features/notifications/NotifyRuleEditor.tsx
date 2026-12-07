import { useState } from 'react';
import type { UseQueryResult } from '@tanstack/react-query';
import { Button } from '../../ui/button.tsx';
import { Pill } from '../../ui/badge.tsx';
import { Select } from '../../ui/Select.tsx';
import { useToast } from '../../ui/toastContext.ts';
import { useQueryGuard } from '../../ui/useQueryGuard.tsx';
import { useChannels } from '../../api/hooks/useNotifications.ts';
import { useT } from '../../i18n/useT.ts';
import { CATEGORY_TONE as TONE, type Category } from './notifyCategory.ts';

type Matrix = Record<string, Category[]>;

/** StoredRules is the API's {on, channels} reading of a rule set. */
export type StoredRules = { rules?: { on: string; channels?: { id: string; name: string }[] | null }[] | null };

/** RuleInput is one rule the editor saves. */
export type RuleInput<C extends Category = Category> = { on: C; channels: string[] };

/** RowChoice is one more choice per channel row, beside its categories (a
 * template rule's "Applies to", backlog 2.157): rules are stored per
 * channel, so the choice is too. `stored` holds the saved value of each
 * channel in a rule; a channel without one (a new rule) takes `fallback`. */
export interface RowChoice {
  label: string;
  options: readonly { value: string; label: string }[];
  stored: Record<string, string>;
  fallback: string;
}

export interface NotifyRuleEditorProps<C extends Category> {
  org: string;
  canWrite: boolean;
  /** The section's title and, when nothing is set, what readers see. */
  title: string;
  none: string;
  /** Says which runs the rules cover, under the title. */
  hint?: string;
  /** The categories this owner takes, in the server's canonical order. */
  categories: readonly C[];
  rules: UseQueryResult<StoredRules>;
  /** A choice per channel row, saved with the rules. */
  rowChoice?: RowChoice;
  /** Saves the rules and, with a rowChoice, each ruled channel's choice
   * (`choices` holds only channels in some rule). */
  onSave: (rules: RuleInput<C>[], choices: Record<string, string>) => Promise<unknown>;
  saving: boolean;
}

/** choiceLabel is a channel's choice as its option's label. */
function choiceLabel(choice: RowChoice, channel: string) {
  const value = choice.stored[channel] ?? choice.fallback;
  return choice.options.find((o) => o.value === value)?.label ?? value;
}

/** NotifyRuleEditor edits one owner's notify rules — a schedule's (spec
 * 2026-09-18 §7), a webhook trigger's or a job template's (backlog 2.72) —
 * as a channel × category matrix, the stored shape: each channel gets at
 * most one message per run, whichever categories it listens to. Readers
 * see the rules as text. */
export function NotifyRuleEditor<C extends Category>(props: NotifyRuleEditorProps<C>) {
  const { org, canWrite, title, none, hint, rules, rowChoice } = props;
  const t = useT();
  const m = t.notifications.ruleEditor;
  const LABEL = m.category;
  const channels = useChannels(org, canWrite);
  // Backlog 2.85: a failed rules query renders the error state in the
  // section's place instead of the section vanishing. The channel-list
  // failure keeps the reader-view surface below: the rules stay readable
  // while only the editing matrix is missing.
  const guard = useQueryGuard(rules);
  if (guard) return guard;
  if (!rules.data) return null;
  const list = rules.data.rules ?? [];
  if (!canWrite || !channels.data) {
    return (
      <section aria-label={title} className="flex flex-col gap-1.5">
        <span className="text-[11px] font-medium text-muted-foreground">{title}</span>
        {hint && <p className="text-xs text-muted-foreground">{hint}</p>}
        {canWrite && channels.isError && (
          <p role="alert" className="text-xs text-destructive">
            {m.channelsFailed}
          </p>
        )}
        {list.length === 0 && <p className="text-xs text-muted-foreground">{none}</p>}
        {list.map((r) => (
          <div key={r.on} className="flex items-center gap-2 text-xs">
            <Pill tone={TONE[r.on as Category]}>{LABEL[r.on as Category]}</Pill>
            <span>→ {(r.channels ?? []).map((c) => (rowChoice ? `${c.name} (${choiceLabel(rowChoice, c.id)})` : c.name)).join(', ')}</span>
          </div>
        ))}
      </section>
    );
  }
  const initial: Matrix = {};
  for (const r of list) for (const c of r.channels ?? []) initial[c.id] = [...(initial[c.id] ?? []), r.on as Category];
  return <RuleMatrix key={JSON.stringify([initial, rowChoice?.stored])} {...props} initial={initial} channels={channels.data.channels ?? []} />;
}

function RuleMatrix<C extends Category>({ title, hint, categories, rowChoice, onSave: save, saving, initial, channels }: NotifyRuleEditorProps<C> & {
  initial: Matrix;
  channels: { id: string; name: string }[];
}) {
  const t = useT();
  const m = t.notifications.ruleEditor;
  const LABEL = m.category;
  const toast = useToast();
  const [matrix, setMatrix] = useState<Matrix>(initial);
  const [picked, setPicked] = useState<Record<string, string>>({});
  const choiceOf = (channel: string) => picked[channel] ?? rowChoice?.stored[channel] ?? rowChoice?.fallback ?? '';

  function toggle(channel: string, cat: Category) {
    const cur = matrix[channel] ?? [];
    setMatrix({ ...matrix, [channel]: cur.includes(cat) ? cur.filter((c) => c !== cat) : [...cur, cat] });
  }

  async function onSave() {
    const body: RuleInput<C>[] = categories
      .map((on) => ({ on, channels: channels.filter((c) => (matrix[c.id] ?? []).includes(on)).map((c) => c.id) }))
      .filter((r) => r.channels.length > 0);
    const choices: Record<string, string> = {};
    if (rowChoice) for (const c of channels) if ((matrix[c.id] ?? []).length > 0) choices[c.id] = choiceOf(c.id);
    try {
      await save(body, choices);
      toast.show(m.saved);
    } catch (err) {
      toast.show(err instanceof Error ? err.message : m.saveFailed, 'destructive');
    }
  }

  return (
    <section aria-label={title} className="flex flex-col gap-2">
      <span className="text-[11px] font-medium text-muted-foreground">{title}</span>
      {hint && <p className="text-xs text-muted-foreground">{hint}</p>}
      {channels.length === 0 ? (
        <p className="text-xs text-muted-foreground">{m.noChannels}</p>
      ) : (
        <table className="text-xs">
          <thead>
            <tr>
              <th className="text-left font-medium text-muted-foreground">{m.channel}</th>
              {categories.map((c) => (
                <th key={c} className="px-1 font-medium">
                  <Pill tone={TONE[c]}>{LABEL[c]}</Pill>
                </th>
              ))}
              {rowChoice && <th className="px-1 text-left font-medium text-muted-foreground">{rowChoice.label}</th>}
            </tr>
          </thead>
          <tbody>
            {channels.map((ch) => (
              <tr key={ch.id}>
                <td className="truncate py-1">{ch.name}</td>
                {categories.map((c) => (
                  <td key={c} className="text-center">
                    <input type="checkbox" aria-label={`${ch.name} ${LABEL[c]}`} checked={(matrix[ch.id] ?? []).includes(c)} onChange={() => toggle(ch.id, c)} />
                  </td>
                ))}
                {rowChoice && (
                  <td className="w-40 px-1">
                    {/* A row in no rule has nothing to apply to. */}
                    <Select
                      aria-label={`${ch.name} ${rowChoice.label}`}
                      options={[...rowChoice.options]}
                      value={choiceOf(ch.id)}
                      onChange={(v) => setPicked({ ...picked, [ch.id]: v })}
                      disabled={(matrix[ch.id] ?? []).length === 0}
                    />
                  </td>
                )}
              </tr>
            ))}
          </tbody>
        </table>
      )}
      <Button type="button" className="self-end" onClick={() => void onSave()} disabled={saving || channels.length === 0}>
        {m.save}
      </Button>
    </section>
  );
}
