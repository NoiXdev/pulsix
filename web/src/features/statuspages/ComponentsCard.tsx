import { useState } from 'react';
import { ArrowDown, ArrowUp, Plus } from 'lucide-react';
import { Button } from '../../ui/button.tsx';
import { Pill } from '../../ui/badge.tsx';
import { useConfirm } from '../../ui/confirmContext.ts';
import { useStatusComponentWrites, useStatusComponents, useStatusPreview, useStatusSections } from '../../api/hooks/useStatusPages.ts';
import type { StatusComponent } from '../../api/types.ts';
import { useT } from '../../i18n/useT.ts';
import { ComponentDialog } from './ComponentDialog.tsx';
import { moved, STATE_TONE } from './statusPagesLogic.ts';
import { useTargetLabel } from './targetLabel.ts';

/**
 * ComponentsCard lists a page's components in page order, each with its
 * section, what it points at, and the state it would show now (the
 * preview, from the same state function the public page uses); above them
 * the page's overall banner. A writer adds, edits, moves and removes them.
 */
export function ComponentsCard({ org, pageId, canWrite }: { org: string; pageId: string; canWrite: boolean }) {
  const t = useT();
  const s = t.statusPages;
  const m = s.componentsList;
  const confirm = useConfirm();
  const components = useStatusComponents(org, pageId);
  const sections = useStatusSections(org, pageId);
  const preview = useStatusPreview(org, pageId);
  const writes = useStatusComponentWrites(org, pageId);
  const targetLabel = useTargetLabel();
  const [dialog, setDialog] = useState<{ component?: StatusComponent } | null>(null);
  const [error, setError] = useState<string | null>(null);
  const list = components.data?.components ?? [];
  const sectionList = sections.data?.sections ?? [];
  const sectionTitle = new Map(sectionList.map((x) => [x.id, x.title]));
  const states = new Map((preview.data?.components ?? []).map((c) => [c.id, c.state]));
  const ids = list.map((c) => c.id);
  const busy = writes.remove.isPending || writes.reorder.isPending;

  async function run(write: () => Promise<unknown>) {
    setError(null);
    try {
      await write();
    } catch (err) {
      setError(err instanceof Error ? err.message : m.failed);
    }
  }

  async function onRemove(c: StatusComponent) {
    if (!(await confirm({ message: m.removeConfirm(c.display_name), confirmLabel: m.remove, destructive: true }))) return;
    await run(() => writes.remove.mutateAsync(c.id));
  }

  function move(id: string, dir: -1 | 1) {
    const next = moved(ids, id, dir);
    if (next) void run(() => writes.reorder.mutateAsync(next));
  }

  return (
    <div className="flex flex-col gap-3 rounded-lg border border-border bg-card p-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <p className="max-w-xl text-xs text-muted-foreground">{m.help}</p>
        {canWrite && (
          <Button type="button" variant="primary" onClick={() => setDialog({})}>
            <Plus size={14} /> {m.add}
          </Button>
        )}
      </div>
      {preview.data && list.length > 0 && (
        <p className="flex items-center gap-2 text-xs">
          <span className="text-muted-foreground">{m.overall}</span>
          <Pill tone={STATE_TONE[preview.data.overall] ?? 'unknown'}>{s.states[preview.data.overall]}</Pill>
        </p>
      )}
      {list.length === 0 ? (
        <p className="text-xs text-muted-foreground">{components.isLoading ? '…' : m.empty}</p>
      ) : (
        <ul className="flex flex-col divide-y divide-border" aria-label={m.title}>
          {list.map((c, i) => {
            const state = states.get(c.id);
            return (
              <li key={c.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 py-2 text-sm">
                <span className="flex min-w-0 flex-1 flex-col">
                  <span className="font-medium">{c.display_name}</span>
                  <span className="text-xs text-muted-foreground">
                    {targetLabel(c.target)}
                    {' · '}
                    {c.section_id ? sectionTitle.get(c.section_id) ?? '' : m.noSection}
                  </span>
                </span>
                {state && <Pill tone={STATE_TONE[state] ?? 'unknown'}>{s.states[state]}</Pill>}
                {canWrite && (
                  <span className="inline-flex gap-1">
                    <Button type="button" variant="ghost" aria-label={m.moveUp(c.display_name)} disabled={busy || i === 0} onClick={() => move(c.id, -1)}>
                      <ArrowUp size={13} />
                    </Button>
                    <Button type="button" variant="ghost" aria-label={m.moveDown(c.display_name)} disabled={busy || i === list.length - 1} onClick={() => move(c.id, 1)}>
                      <ArrowDown size={13} />
                    </Button>
                    <Button type="button" variant="ghost" onClick={() => setDialog({ component: c })}>
                      {m.edit}
                    </Button>
                    <Button type="button" variant="ghost" disabled={busy} onClick={() => void onRemove(c)}>
                      {m.remove}
                    </Button>
                  </span>
                )}
              </li>
            );
          })}
        </ul>
      )}
      {error && (
        <p role="alert" className="text-xs text-[var(--px-crit)]">
          {error}
        </p>
      )}
      {dialog && <ComponentDialog org={org} pageId={pageId} sections={sectionList} component={dialog.component} onClose={() => setDialog(null)} />}
    </div>
  );
}
