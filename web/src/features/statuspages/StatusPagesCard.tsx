import { useState, type FormEvent } from 'react';
import { Link } from '@tanstack/react-router';
import { Megaphone, Plus } from 'lucide-react';
import { Button } from '../../ui/button.tsx';
import { Dialog } from '../../ui/dialog.tsx';
import { Field } from '../../ui/field.tsx';
import { Input } from '../../ui/input.tsx';
import { Select } from '../../ui/Select.tsx';
import { useConfirm } from '../../ui/confirmContext.ts';
import { useToast } from '../../ui/toastContext.ts';
import { useAddStatusComponent, useRemoveStatusComponent, useStatusPages, useStatusPlacements, useStatusSections } from '../../api/hooks/useStatusPages.ts';
import type { StatusComponentInput } from '../../api/types.ts';
import { useT } from '../../i18n/useT.ts';
import { useTargetLabel } from './targetLabel.ts';
import { NewIncidentFrom } from './incidents/NewIncidentFrom.tsx';

export type StatusCardTarget = { kind: 'host'; hostId: string; client?: boolean } | { kind: 'group'; groupId: string };

/**
 * StatusPagesCard is the "Status pages" card of a host and of a monitoring
 * group (backlog 5.4): the components that point here, with their page,
 * section and display name. With statuspages.write it shows this on a page
 * ("Show on status page…") and removes a component, and opens an incident
 * with the components that show this prefilled ("Create incident", plan 5B
 * R8). A client device is listed but cannot be added: only servers count.
 */
export function StatusPagesCard({ org, target, canWrite }: { org: string; target: StatusCardTarget; canWrite: boolean }) {
  const t = useT();
  const m = t.statusPages.card;
  const confirm = useConfirm();
  const toast = useToast();
  const targetLabel = useTargetLabel();
  const placements = useStatusPlacements(org, target.kind === 'host' ? { hostId: target.hostId } : { groupId: target.groupId });
  const remove = useRemoveStatusComponent(org);
  const [adding, setAdding] = useState(false);
  const [incident, setIncident] = useState(false);
  const list = placements.data?.components ?? [];
  const client = target.kind === 'host' && target.client;

  async function onRemove(pageId: string, componentId: string, name: string, page: string) {
    if (!(await confirm({ message: m.removeConfirm(name, page), confirmLabel: m.remove, destructive: true }))) return;
    try {
      await remove.mutateAsync({ pageId, componentId });
      toast.show(m.removed);
    } catch (err) {
      toast.show(err instanceof Error ? err.message : m.failed, 'destructive');
    }
  }

  return (
    <section aria-labelledby="status-pages-card-title" className="flex flex-col gap-2 rounded-lg border border-border bg-card p-4">
      <div className="flex items-start justify-between gap-3">
        <div>
          <h2 id="status-pages-card-title" className="text-sm font-semibold">
            {m.title}
          </h2>
          <p className="mt-1 text-xs text-muted-foreground">{m.help}</p>
        </div>
        {canWrite && !client && (
          <div className="flex flex-wrap justify-end gap-2">
            <Button type="button" onClick={() => setIncident(true)}>
              <Megaphone size={13} /> {t.incidents.create.button}
            </Button>
            <Button type="button" onClick={() => setAdding(true)}>
              <Plus size={13} /> {m.show}
            </Button>
          </div>
        )}
      </div>
      {client && <p className="text-xs text-muted-foreground">{m.clientNote}</p>}
      {list.length === 0 ? (
        <p className="text-xs text-muted-foreground">{placements.isLoading ? '…' : m.empty}</p>
      ) : (
        <ul className="flex flex-col divide-y divide-border">
          {list.map((p) => (
            <li key={p.component.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 py-2 text-xs">
              <Link to="/o/$org/status-pages/$id" params={{ org, id: p.component.page_id }} className="font-medium hover:underline">
                {p.page_name}
              </Link>
              {p.section_title && <span className="text-muted-foreground">{p.section_title}</span>}
              <span>{p.component.display_name}</span>
              {p.component.target.kind === 'check' && <span className="text-muted-foreground">{targetLabel(p.component.target)}</span>}
              {canWrite && (
                <Button
                  type="button"
                  variant="ghost"
                  className="ml-auto"
                  disabled={remove.isPending}
                  onClick={() => void onRemove(p.component.page_id, p.component.id, p.component.display_name, p.page_name)}
                >
                  {m.remove}
                </Button>
              )}
            </li>
          ))}
        </ul>
      )}
      {adding && <AddToPageDialog org={org} target={target} onClose={() => setAdding(false)} />}
      {incident && (
        <NewIncidentFrom
          org={org}
          subject={target.kind === 'host' ? { hostId: target.hostId } : { groupId: target.groupId }}
          onClose={() => setIncident(false)}
        />
      )}
    </section>
  );
}

function AddToPageDialog({ org, target, onClose }: { org: string; target: StatusCardTarget; onClose: () => void }) {
  const t = useT();
  const m = t.statusPages.card;
  const d = t.statusPages.dialog;
  const toast = useToast();
  const pages = useStatusPages(org);
  const add = useAddStatusComponent(org);
  const [pageId, setPageId] = useState('');
  const [displayName, setDisplayName] = useState('');
  const [sectionId, setSectionId] = useState('');
  const [error, setError] = useState<string | null>(null);
  const sections = useStatusSections(org, pageId, !!pageId);
  const pageList = pages.data?.pages ?? [];
  const sectionList = sections.data?.sections ?? [];

  async function submit(e: FormEvent) {
    e.preventDefault();
    setError(null);
    const body: StatusComponentInput = {
      display_name: displayName.trim(),
      section_id: sectionId,
      target: target.kind === 'host' ? { kind: 'host', host_id: target.hostId } : { kind: 'group', group_id: target.groupId },
    };
    try {
      await add.mutateAsync({ pageId, body });
      toast.show(m.added);
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : m.failed);
    }
  }

  return (
    <Dialog open onClose={onClose} title={m.dialogTitle}>
      <form className="flex flex-col gap-3" onSubmit={(e) => void submit(e)}>
        {pages.data && pageList.length === 0 ? (
          <p className="text-xs text-muted-foreground">{m.noPages}</p>
        ) : (
          <Field id="status-card-page" label={m.page}>
            <Select
              id="status-card-page"
              placeholder={m.page}
              required
              value={pageId}
              onChange={(v) => (setPageId(v), setSectionId(''))}
              options={pageList.map((p) => ({ value: p.id, label: p.name }))}
            />
          </Field>
        )}
        <Field id="status-card-name" label={d.displayName} hint={d.displayNameHelp}>
          <Input id="status-card-name" value={displayName} maxLength={100} required onChange={(e) => setDisplayName(e.target.value)} />
        </Field>
        {sectionList.length > 0 && (
          <Field id="status-card-section" label={d.section}>
            <Select
              id="status-card-section"
              placeholder={d.noSection}
              value={sectionId}
              onChange={setSectionId}
              options={sectionList.map((s) => ({ value: s.id, label: s.title }))}
            />
          </Field>
        )}
        {error && (
          <p role="alert" className="text-xs text-[var(--px-crit)]">
            {error}
          </p>
        )}
        <div className="flex justify-end gap-2">
          <Button type="button" onClick={onClose}>
            {t.common.cancel}
          </Button>
          <Button type="submit" variant="primary" disabled={add.isPending || !pageId || !displayName.trim()}>
            {d.save}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}
