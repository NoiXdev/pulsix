import { useState, type FormEvent } from 'react';
import { ArrowDown, ArrowUp } from 'lucide-react';
import { Button } from '../../ui/button.tsx';
import { Input } from '../../ui/input.tsx';
import { useConfirm } from '../../ui/confirmContext.ts';
import { useStatusSectionWrites, useStatusSections } from '../../api/hooks/useStatusPages.ts';
import type { StatusSection } from '../../api/types.ts';
import { useT } from '../../i18n/useT.ts';
import { moved } from './statusPagesLogic.ts';

/** SectionsCard lists a page's section headings in order; a writer adds,
 * renames, moves and deletes them. Deleting a heading keeps its
 * components on the page. */
export function SectionsCard({ org, pageId, canWrite }: { org: string; pageId: string; canWrite: boolean }) {
  const t = useT();
  const m = t.statusPages.sections;
  const confirm = useConfirm();
  const sections = useStatusSections(org, pageId);
  const writes = useStatusSectionWrites(org, pageId);
  const [title, setTitle] = useState('');
  const [error, setError] = useState<string | null>(null);
  const list = sections.data?.sections ?? [];
  const ids = list.map((s) => s.id);
  const busy = writes.create.isPending || writes.rename.isPending || writes.remove.isPending || writes.reorder.isPending;

  async function run(write: () => Promise<unknown>) {
    setError(null);
    try {
      await write();
      return true;
    } catch (err) {
      setError(err instanceof Error ? err.message : m.failed);
      return false;
    }
  }

  async function add(e: FormEvent) {
    e.preventDefault();
    if (await run(() => writes.create.mutateAsync(title.trim()))) setTitle('');
  }

  async function onRemove(s: StatusSection) {
    if (!(await confirm({ message: m.removeConfirm(s.title), confirmLabel: m.remove, destructive: true }))) return;
    await run(() => writes.remove.mutateAsync(s.id));
  }

  function move(id: string, dir: -1 | 1) {
    const next = moved(ids, id, dir);
    if (next) void run(() => writes.reorder.mutateAsync(next));
  }

  return (
    <div className="flex max-w-2xl flex-col gap-3 rounded-lg border border-border bg-card p-4">
      <p className="text-xs text-muted-foreground">{m.help}</p>
      {list.length === 0 ? (
        <p className="text-xs text-muted-foreground">{m.empty}</p>
      ) : (
        <ul className="flex flex-col divide-y divide-border">
          {list.map((s, i) => (
            <SectionRow
              key={s.id}
              section={s}
              first={i === 0}
              last={i === list.length - 1}
              canWrite={canWrite}
              busy={busy}
              onRename={(title) => run(() => writes.rename.mutateAsync({ sectionId: s.id, title }))}
              onMove={(dir) => move(s.id, dir)}
              onRemove={() => void onRemove(s)}
            />
          ))}
        </ul>
      )}
      {canWrite && (
        <form className="flex items-center gap-2" onSubmit={(e) => void add(e)}>
          <Input aria-label={m.newTitle} placeholder={m.newTitle} value={title} maxLength={100} onChange={(e) => setTitle(e.target.value)} />
          <Button type="submit" disabled={busy || !title.trim()}>
            {m.add}
          </Button>
        </form>
      )}
      {error && (
        <p role="alert" className="text-xs text-[var(--px-crit)]">
          {error}
        </p>
      )}
    </div>
  );
}

function SectionRow({
  section, first, last, canWrite, busy, onRename, onMove, onRemove,
}: {
  section: StatusSection;
  first: boolean;
  last: boolean;
  canWrite: boolean;
  busy: boolean;
  onRename: (title: string) => Promise<boolean>;
  onMove: (dir: -1 | 1) => void;
  onRemove: () => void;
}) {
  const t = useT();
  const m = t.statusPages.sections;
  const c = t.statusPages.componentsList;
  const [editing, setEditing] = useState(false);
  const [title, setTitle] = useState(section.title);

  if (editing) {
    return (
      <li className="py-2">
        <form
          className="flex items-center gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            void onRename(title.trim()).then((ok) => ok && setEditing(false));
          }}
        >
          <Input aria-label={m.rename} value={title} maxLength={100} onChange={(e) => setTitle(e.target.value)} />
          <Button type="submit" disabled={busy || !title.trim()}>
            {m.save}
          </Button>
          <Button type="button" variant="ghost" onClick={() => setEditing(false)}>
            {t.common.cancel}
          </Button>
        </form>
      </li>
    );
  }
  return (
    <li className="flex items-center gap-2 py-2 text-sm">
      <span className="flex-1 font-medium">{section.title}</span>
      {canWrite && (
        <>
          <Button type="button" variant="ghost" aria-label={c.moveUp(section.title)} disabled={busy || first} onClick={() => onMove(-1)}>
            <ArrowUp size={13} />
          </Button>
          <Button type="button" variant="ghost" aria-label={c.moveDown(section.title)} disabled={busy || last} onClick={() => onMove(1)}>
            <ArrowDown size={13} />
          </Button>
          <Button type="button" variant="ghost" disabled={busy} onClick={() => setEditing(true)}>
            {m.rename}
          </Button>
          <Button type="button" variant="ghost" disabled={busy} onClick={onRemove}>
            {m.remove}
          </Button>
        </>
      )}
    </li>
  );
}
