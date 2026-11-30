import type { ReactNode } from 'react';
import { FlaskConical, Play } from 'lucide-react';
import { useT } from '../i18n/useT.ts';
import { Button } from './button.tsx';

/** One line of what a run start will run: a label and its value. */
export interface RunStartFact {
  label: string;
  value: ReactNode;
}

/** RunStartFacts lists what a run will run (template, hosts, values),
 * label beside value, in the run start dialogs (backlog 2.150). */
export function RunStartFacts({ items, label }: { items: readonly RunStartFact[]; label?: string }) {
  if (items.length === 0) return null;
  return (
    <dl aria-label={label} className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-[13px]">
      {items.map((item) => (
        <div key={item.label} className="contents">
          <dt className="text-muted-foreground">{item.label}</dt>
          <dd className="min-w-0 break-words">{item.value}</dd>
        </div>
      ))}
    </dl>
  );
}

/** How a run start was chosen: for real, or as a dry run. */
export type RunStartMode = 'run' | 'dry';

/**
 * RunStartActions ends every run start (backlog 2.150): Cancel, Start as
 * dry run and Start run. Both start buttons are plain buttons, never a
 * form's submit, so Enter in a field never starts a run; with
 * `focusCancel` Cancel takes the focus when the dialog opens (the
 * `autofocus` attribute a modal dialog honours, and a focus on mount), as
 * the app's confirmations do. `noDryRun` hides Start as dry run and says
 * why instead; `note` is said above the buttons.
 */
export function RunStartActions({
  onCancel,
  onStart,
  busy = false,
  startDisabled = false,
  dryRunDisabled = false,
  noDryRun,
  focusCancel = false,
  note,
}: {
  onCancel: () => void;
  onStart: (mode: RunStartMode) => void;
  /** A start is in flight: neither start button can be pressed again. */
  busy?: boolean;
  startDisabled?: boolean;
  dryRunDisabled?: boolean;
  noDryRun?: string;
  focusCancel?: boolean;
  note?: ReactNode;
}) {
  const t = useT().ui.runStart;
  return (
    <div className="flex flex-col gap-2">
      {note && <div className="text-[12px] text-muted-foreground">{note}</div>}
      {noDryRun && (
        <p role="note" className="text-[12px] text-muted-foreground">
          {noDryRun}
        </p>
      )}
      <div className="flex flex-wrap justify-end gap-2">
        <Button
          type="button"
          onClick={onCancel}
          autoFocus={focusCancel}
          ref={(el) => {
            if (el && focusCancel) el.setAttribute('autofocus', '');
          }}
        >
          {t.cancel}
        </Button>
        {!noDryRun && (
          <Button type="button" onClick={() => onStart('dry')} disabled={busy || dryRunDisabled}>
            <FlaskConical size={14} /> {t.dryRun}
          </Button>
        )}
        <Button type="button" variant="primary" onClick={() => onStart('run')} disabled={busy || startDisabled}>
          <Play size={14} /> {t.start}
        </Button>
      </div>
    </div>
  );
}
