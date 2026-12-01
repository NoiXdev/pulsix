import { useId, useState, type FormEvent } from 'react';
import { Button } from '../../../ui/button.tsx';
import { Dialog } from '../../../ui/dialog.tsx';
import { Field } from '../../../ui/field.tsx';
import { Input } from '../../../ui/input.tsx';
import { Select } from '../../../ui/Select.tsx';
import { useCreateIncident, useUpdateIncident } from '../../../api/hooks/useIncidents.ts';
import { useStatusComponentsOfPages, useStatusPages } from '../../../api/hooks/useStatusPages.ts';
import type { Incident, IncidentImpact, IncidentStatus } from '../../../api/types.ts';
import { useT } from '../../../i18n/useT.ts';
import { IMPACTS, keepOnPages, STATUSES, toggle } from './incidentsLogic.ts';
import { MarkdownField } from './MarkdownField.tsx';

/** IncidentPrefill is what an entry point fills in (plan 5B R8): the
 * pages and components that show the host, group or alert, and the alert
 * itself. The title always starts empty: an alert's text is internal. */
export interface IncidentPrefill {
  pageIds: string[];
  componentIds: string[];
  alertId?: string;
}

/**
 * IncidentDialog opens a new incident (title, impact, status, the first
 * update with a preview, pages and affected components) or, given
 * `incident`, changes an existing one's title, impact, pages and
 * components. Only components of the chosen pages can be picked;
 * unticking a page drops its components (plan 5B R5, R6).
 */
export function IncidentDialog({
  org,
  incident,
  prefill,
  onClose,
  onSaved,
}: {
  org: string;
  incident?: Incident;
  prefill?: IncidentPrefill;
  onClose: () => void;
  onSaved?: (incident: Incident) => void;
}) {
  const t = useT();
  const d = t.incidents.dialog;
  const id = useId();
  const editing = !!incident;
  const [title, setTitle] = useState(incident?.title ?? '');
  const [impact, setImpact] = useState<IncidentImpact>(incident?.impact ?? 'outage');
  const [status, setStatus] = useState<IncidentStatus>('investigating');
  const [body, setBody] = useState('');
  const [pageIds, setPageIds] = useState<string[]>(incident ? (incident.pages ?? []).map((p) => p.id) : (prefill?.pageIds ?? []));
  const [componentIds, setComponentIds] = useState<string[]>(incident ? (incident.components ?? []).map((c) => c.id) : (prefill?.componentIds ?? []));
  const [error, setError] = useState<string | null>(null);
  const pages = useStatusPages(org);
  const pageList = pages.data?.pages ?? [];
  const chosen = pageList.filter((p) => pageIds.includes(p.id));
  const comps = useStatusComponentsOfPages(
    org,
    chosen.map((p) => p.id),
  );
  const componentPage = new Map<string, string>();
  for (const q of comps) for (const c of q.data?.components ?? []) componentPage.set(c.id, c.page_id);
  const create = useCreateIncident(org);
  const update = useUpdateIncident(org, incident?.id ?? '');
  const pending = create.isPending || update.isPending;

  function togglePage(pageId: string) {
    const next = toggle(pageIds, pageId);
    setPageIds(next);
    setComponentIds((cs) => keepOnPages(cs, next, componentPage));
  }

  async function submit(e: FormEvent) {
    e.preventDefault();
    setError(null);
    const settings = { title: title.trim(), impact, page_ids: pageIds, component_ids: keepOnPages(componentIds, pageIds, componentPage) };
    try {
      const out = editing
        ? await update.mutateAsync(settings)
        : await create.mutateAsync({ ...settings, status, body, alert_id: prefill?.alertId || undefined });
      onSaved?.(out.incident);
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : d.failed);
    }
  }

  return (
    <Dialog open onClose={onClose} title={editing ? d.editTitle : d.createTitle} size="wide">
      <form className="flex flex-col gap-3" onSubmit={(e) => void submit(e)}>
        {prefill && (prefill.pageIds.length > 0 || prefill.alertId) && (
          <p className="text-xs text-muted-foreground">
            {prefill.pageIds.length > 0 && d.prefilled} {prefill.alertId && d.alertLinked}
          </p>
        )}
        <Field id={`${id}-title`} label={d.title} hint={d.titleHelp}>
          <Input id={`${id}-title`} value={title} maxLength={100} required onChange={(e) => setTitle(e.target.value)} />
        </Field>
        <div className="grid gap-3 sm:grid-cols-2">
          <Field id={`${id}-impact`} label={d.impact} hint={d.impactHelp}>
            <Select
              id={`${id}-impact`}
              value={impact}
              onChange={(v) => setImpact(v as IncidentImpact)}
              options={IMPACTS.map((i) => ({ value: i, label: t.incidents.impacts[i] }))}
            />
          </Field>
          {!editing && (
            <Field id={`${id}-status`} label={d.status}>
              <Select
                id={`${id}-status`}
                value={status}
                onChange={(v) => setStatus(v as IncidentStatus)}
                options={STATUSES.map((s) => ({ value: s, label: t.incidents.statuses[s] }))}
              />
            </Field>
          )}
        </div>
        {!editing && <MarkdownField org={org} id={`${id}-body`} label={d.body} value={body} onChange={setBody} />}
        <div role="group" aria-label={d.pages} className="flex flex-col gap-1">
          <span className="text-xs font-medium">{d.pages}</span>
          {pages.isSuccess && pageList.length === 0 && <p className="text-xs text-muted-foreground">{d.noPages}</p>}
          {pageList.map((p) => (
            <label key={p.id} className="flex items-center gap-2 text-xs">
              <input type="checkbox" checked={pageIds.includes(p.id)} onChange={() => togglePage(p.id)} />
              <span>{p.name}</span>
              {!p.published && <span className="text-muted-foreground">{d.unpublished}</span>}
            </label>
          ))}
        </div>
        {chosen.length > 0 && (
          <div role="group" aria-label={d.components} className="flex flex-col gap-1">
            <span className="text-xs font-medium">{d.components}</span>
            <p className="text-xs text-muted-foreground">{d.componentsHelp}</p>
            {chosen.map((p, i) => {
              const list = comps[i]?.data?.components ?? [];
              return (
                <div key={p.id} className="flex flex-col gap-1 pl-1">
                  {chosen.length > 1 && <span className="text-xs text-muted-foreground">{p.name}</span>}
                  {comps[i]?.isSuccess && list.length === 0 && <p className="text-xs text-muted-foreground">{d.noComponents}</p>}
                  {list.map((c) => (
                    <label key={c.id} className="flex items-center gap-2 text-xs">
                      <input type="checkbox" checked={componentIds.includes(c.id)} onChange={() => setComponentIds((cs) => toggle(cs, c.id))} />
                      <span>{c.display_name}</span>
                    </label>
                  ))}
                </div>
              );
            })}
          </div>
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
          <Button type="submit" variant="primary" disabled={pending || !title.trim() || pageIds.length === 0 || (!editing && !body.trim())}>
            {editing ? d.save : d.create}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}
