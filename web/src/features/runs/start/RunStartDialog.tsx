import { useState, type ReactNode } from 'react';
import { Dialog } from '../../../ui/dialog.tsx';
import { RunStartActions, RunStartFacts, type RunStartFact, type RunStartMode } from '../../../ui/run-start.tsx';
import { useT } from '../../../i18n/useT.ts';

/**
 * RunStartDialog is the question a run start asks first when there is
 * nothing to choose but how (backlog 2.150): what will run, then Cancel
 * (focused, so a reflex Enter starts nothing), Start as dry run and Start
 * run. `onStart` starts it (and moves to the run); a failure is shown in
 * the dialog, which stays open, otherwise it closes. From the first press
 * until a failure neither start can be pressed again: a run that started
 * leaves the dialog open while the route changes.
 */
export function RunStartDialog({
  title,
  facts,
  note,
  noDryRun,
  startDisabled,
  onStart,
  onClose,
  children,
}: {
  title: string;
  facts: readonly RunStartFact[];
  note?: ReactNode;
  noDryRun?: string;
  startDisabled?: boolean;
  onStart: (mode: RunStartMode) => Promise<void>;
  onClose: () => void;
  children?: ReactNode;
}) {
  const t = useT();
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function start(mode: RunStartMode) {
    if (submitting) return;
    setError(null);
    setSubmitting(true);
    try {
      await onStart(mode);
      onClose();
    } catch (err) {
      setSubmitting(false);
      setError(err instanceof Error ? err.message : t.runs.start.failed);
    }
  }

  return (
    <Dialog open onClose={onClose} title={title}>
      <div className="flex flex-col gap-3">
        <RunStartFacts items={facts} label={title} />
        {children}
        {error && (
          <p role="alert" className="text-xs text-destructive">
            {error}
          </p>
        )}
        <RunStartActions
          focusCancel
          onCancel={onClose}
          onStart={(mode) => void start(mode)}
          busy={submitting}
          startDisabled={startDisabled}
          noDryRun={noDryRun}
          note={note}
        />
      </div>
    </Dialog>
  );
}
