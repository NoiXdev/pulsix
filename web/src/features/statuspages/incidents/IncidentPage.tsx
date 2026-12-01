import { useId, useState, type FormEvent } from 'react';
import { Link, useNavigate, useParams } from '@tanstack/react-router';
import { ArrowLeft, Pencil, Trash2 } from 'lucide-react';
import { Button } from '../../../ui/button.tsx';
import { Pill } from '../../../ui/badge.tsx';
import { Dialog } from '../../../ui/dialog.tsx';
import { Field } from '../../../ui/field.tsx';
import { Select } from '../../../ui/Select.tsx';
import { QueryLoading } from '../../../ui/QueryState.tsx';
import { useQueryGuard } from '../../../ui/useQueryGuard.tsx';
import { useConfirm } from '../../../ui/confirmContext.ts';
import { useToast } from '../../../ui/toastContext.ts';
import { useOrg } from '../../../api/hooks/useOrgs.ts';
import { useDeleteIncident, useIncident, useIncidentUpdateWrites } from '../../../api/hooks/useIncidents.ts';
import type { Incident, IncidentStatus, IncidentUpdate } from '../../../api/types.ts';
import { may } from '../../../lib/roles.ts';
import { useFormat } from '../../../i18n/format.ts';
import { useT } from '../../../i18n/useT.ts';
import { impactTone, STATUSES, statusTone } from './incidentsLogic.ts';
import { IncidentDialog } from './IncidentDialog.tsx';
import { MarkdownField } from './MarkdownField.tsx';
import { RenderedMarkdown } from './RenderedMarkdown.tsx';
import { AlertTimelinePanel } from '../../alerts/AlertTimelinePanel.tsx';

/**
 * IncidentPage is one incident (plan 5B R18): its impact and status, the
 * pages it is published on and the components it affects, the alert it
 * was started from (only when the API names it, i.e. for members who can
 * read alerts), its updates newest first as the status page renders them,
 * and for operators Post update, Edit and Delete.
 */
export function IncidentPage() {
  const t = useT();
  const { org, id } = useParams({ strict: false }) as { org: string; id: string };
  const orgInfo = useOrg(org);
  const role = orgInfo.data?.org.role;
  const canWrite = may(role, 'statuspages.write');
  const incident = useIncident(org, id, !!orgInfo.data && may(role, 'statuspages.read'));
  const guard = useQueryGuard(incident);
  if (!orgInfo.data) return <QueryLoading />;
  if (!may(role, 'statuspages.read')) return <p className="text-sm text-muted-foreground">{t.statusPages.noAccess}</p>;
  if (guard) return guard;
  if (!incident.data) return <QueryLoading />;
  return <IncidentView org={org} incident={incident.data.incident} canWrite={canWrite} />;
}

function IncidentView({ org, incident, canWrite }: { org: string; incident: Incident; canWrite: boolean }) {
  const t = useT();
  const s = t.incidents;
  const fmt = useFormat();
  const confirm = useConfirm();
  const toast = useToast();
  const navigate = useNavigate();
  const remove = useDeleteIncident(org);
  const [editing, setEditing] = useState(false);
  const [showAlert, setShowAlert] = useState(false);
  const pages = incident.pages ?? [];
  const components = incident.components ?? [];

  async function onDelete() {
    if (!(await confirm({ message: s.page.deleteConfirm(incident.title), confirmLabel: s.page.deleteIncident, destructive: true }))) return;
    try {
      await remove.mutateAsync(incident.id);
      toast.show(s.page.deleted);
      void navigate({ to: '/o/$org/status-pages', params: { org }, search: { tab: 'incidents' } });
    } catch (err) {
      toast.show(err instanceof Error ? err.message : s.dialog.failed, 'destructive');
    }
  }

  return (
    <div className="flex flex-col gap-6">
      <div className="flex flex-col gap-2">
        <Link
          to="/o/$org/status-pages"
          params={{ org }}
          search={{ tab: 'incidents' }}
          className="inline-flex items-center gap-1 text-xs text-muted-foreground hover:text-foreground"
        >
          <ArrowLeft size={12} /> {s.page.back}
        </Link>
        <div className="flex flex-wrap items-center gap-3">
          <h1 className="text-xl font-semibold">{incident.title}</h1>
          <Pill tone={impactTone(incident.impact)}>{s.impacts[incident.impact]}</Pill>
          <Pill tone={statusTone(incident.status)}>{s.statuses[incident.status]}</Pill>
          {canWrite && (
            <span className="ml-auto flex gap-2">
              <Button type="button" onClick={() => setEditing(true)}>
                <Pencil size={13} /> {s.page.editIncident}
              </Button>
              <Button type="button" variant="ghost" disabled={remove.isPending} onClick={() => void onDelete()}>
                <Trash2 size={13} /> {s.page.deleteIncident}
              </Button>
            </span>
          )}
        </div>
      </div>
      <dl className="grid gap-3 rounded-lg border border-border bg-card p-4 text-sm sm:grid-cols-[max-content_1fr]">
        <dt className="text-xs text-muted-foreground">{s.page.pages}</dt>
        <dd className="flex flex-wrap gap-x-3">
          {pages.length === 0 ? (
            <span className="text-xs text-[var(--px-warn)]">{s.onNoPageHint}</span>
          ) : (
            pages.map((p) => (
              <Link key={p.id} to="/o/$org/status-pages/$id" params={{ org, id: p.id }} className="hover:underline">
                {p.name}
              </Link>
            ))
          )}
        </dd>
        <dt className="text-xs text-muted-foreground">{s.page.components}</dt>
        <dd>{components.length === 0 ? <span className="text-muted-foreground">{s.page.none}</span> : components.map((c) => c.name).join(', ')}</dd>
        {incident.alert_id && (
          <>
            <dt className="text-xs text-muted-foreground">{s.page.alert}</dt>
            <dd>
              {/* The alert itself, its timeline in a dialog (fix round 1,
                  finding 7): the list has no link to one alert. */}
              <Button type="button" variant="ghost" onClick={() => setShowAlert(true)}>
                {s.page.showAlert}
              </Button>
            </dd>
          </>
        )}
      </dl>
      {canWrite && <PostUpdate org={org} incident={incident} />}
      <section aria-labelledby="incident-updates" className="flex flex-col gap-2">
        <h2 id="incident-updates" className="text-sm font-semibold">
          {s.page.updates}
        </h2>
        <ol className="flex flex-col divide-y divide-border rounded-lg border border-border bg-card">
          {(incident.updates ?? []).map((u) => (
            <UpdateRow key={u.id} org={org} incidentId={incident.id} update={u} canWrite={canWrite} when={fmt.dateTime(u.created_at)} />
          ))}
        </ol>
      </section>
      {editing && <IncidentDialog org={org} incident={incident} onClose={() => setEditing(false)} onSaved={() => toast.show(s.page.saved)} />}
      {showAlert && incident.alert_id && (
        <Dialog open onClose={() => setShowAlert(false)} title={s.page.alert}>
          <AlertTimelinePanel org={org} alertId={incident.alert_id} />
        </Dialog>
      )}
    </div>
  );
}

function PostUpdate({ org, incident }: { org: string; incident: Incident }) {
  const t = useT();
  const s = t.incidents;
  const id = useId();
  const toast = useToast();
  const writes = useIncidentUpdateWrites(org, incident.id);
  const [status, setStatus] = useState<IncidentStatus>(incident.status);
  const [body, setBody] = useState('');
  const [error, setError] = useState<string | null>(null);

  async function submit(e: FormEvent) {
    e.preventDefault();
    setError(null);
    try {
      await writes.post.mutateAsync({ status, body });
      setBody('');
      toast.show(s.page.posted);
    } catch (err) {
      setError(err instanceof Error ? err.message : s.page.postFailed);
    }
  }

  return (
    <form aria-label={s.page.post} className="flex flex-col gap-3 rounded-lg border border-border bg-card p-4" onSubmit={(e) => void submit(e)}>
      <h2 className="text-sm font-semibold">{s.page.post}</h2>
      <div className="w-56">
        <Field id={`${id}-status`} label={s.dialog.status}>
          <Select
            id={`${id}-status`}
            value={status}
            onChange={(v) => setStatus(v as IncidentStatus)}
            options={STATUSES.map((st) => ({ value: st, label: s.statuses[st] }))}
          />
        </Field>
      </div>
      <MarkdownField org={org} id={`${id}-body`} label={s.page.message} value={body} onChange={setBody} />
      {error && (
        <p role="alert" className="text-xs text-[var(--px-crit)]">
          {error}
        </p>
      )}
      <div className="flex justify-end">
        <Button type="submit" variant="primary" disabled={writes.post.isPending || !body.trim()}>
          {s.page.post}
        </Button>
      </div>
    </form>
  );
}

function UpdateRow({ org, incidentId, update, canWrite, when }: { org: string; incidentId: string; update: IncidentUpdate; canWrite: boolean; when: string }) {
  const t = useT();
  const s = t.incidents;
  const confirm = useConfirm();
  const toast = useToast();
  const writes = useIncidentUpdateWrites(org, incidentId);
  const [editing, setEditing] = useState(false);

  async function onRemove() {
    if (!(await confirm({ message: s.page.removeConfirm, confirmLabel: s.page.remove, destructive: true }))) return;
    try {
      await writes.remove.mutateAsync(update.id);
      toast.show(s.page.removed);
    } catch (err) {
      toast.show(err instanceof Error ? err.message : s.page.postFailed, 'destructive');
    }
  }

  return (
    <li className="flex flex-col gap-1 px-4 py-3">
      <div className="flex flex-wrap items-center gap-2 text-xs">
        <Pill tone={statusTone(update.status)}>{s.statuses[update.status]}</Pill>
        <span className="text-muted-foreground">{when}</span>
        {update.edited_at && <span className="text-muted-foreground">({s.page.edited})</span>}
        {update.first && <span className="text-muted-foreground">· {s.page.first}</span>}
        {canWrite && (
          <span className="ml-auto flex gap-1">
            <Button type="button" variant="ghost" onClick={() => setEditing(true)}>
              {s.page.edit}
            </Button>
            {!update.first && (
              <Button type="button" variant="ghost" disabled={writes.remove.isPending} onClick={() => void onRemove()}>
                {s.page.remove}
              </Button>
            )}
          </span>
        )}
      </div>
      <RenderedMarkdown html={update.body_html} />
      {editing && <EditUpdateDialog org={org} incidentId={incidentId} update={update} onClose={() => setEditing(false)} />}
    </li>
  );
}

function EditUpdateDialog({ org, incidentId, update, onClose }: { org: string; incidentId: string; update: IncidentUpdate; onClose: () => void }) {
  const t = useT();
  const s = t.incidents;
  const id = useId();
  const writes = useIncidentUpdateWrites(org, incidentId);
  const [body, setBody] = useState(update.body);
  const [error, setError] = useState<string | null>(null);

  async function submit(e: FormEvent) {
    e.preventDefault();
    setError(null);
    try {
      await writes.edit.mutateAsync({ updateId: update.id, body });
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : s.page.postFailed);
    }
  }

  return (
    <Dialog open onClose={onClose} title={s.page.editTitle} size="wide">
      <form className="flex flex-col gap-3" onSubmit={(e) => void submit(e)}>
        <p className="text-xs text-muted-foreground">{s.page.editHelp}</p>
        <MarkdownField org={org} id={`${id}-body`} label={s.page.message} value={body} onChange={setBody} />
        {error && (
          <p role="alert" className="text-xs text-[var(--px-crit)]">
            {error}
          </p>
        )}
        <div className="flex justify-end gap-2">
          <Button type="button" onClick={onClose}>
            {t.common.cancel}
          </Button>
          <Button type="submit" variant="primary" disabled={writes.edit.isPending || !body.trim()}>
            {s.dialog.save}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}
