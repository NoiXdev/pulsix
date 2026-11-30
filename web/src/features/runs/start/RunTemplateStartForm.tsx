import { useState } from 'react';
import { RunStartActions, RunStartFacts, type RunStartFact, type RunStartMode } from '../../../ui/run-start.tsx';
import { useDryRunTemplateById, useRunTemplateById, useTemplateEnrollment } from '../../../api/hooks/useTemplates.ts';
import type { Template } from '../../../api/types.ts';
import { useT } from '../../../i18n/useT.ts';
import { FollowUpsField } from '../../templates/FollowUpsField.tsx';
import { TemplateFacts } from '../../templates/TemplateFacts.tsx';
import { followUpIds, sameIds } from '../../templates/followUps.ts';
import { useOpenStartedRun } from './useOpenStartedRun.ts';

/**
 * RunTemplateStartForm is the part of every template start that says what
 * will run and asks how (backlog 2.150): the template with its playbook,
 * source and targets, the one host when the start is narrowed to it, the
 * hosts a run enrols the agent on (read fresh: spec 2026-11-25 B, so the
 * confirmation that used to be a second dialog is a line here), the
 * follow-ups for this run, then Cancel, Start as dry run and Start run.
 *
 * Start run sends the follow-ups only when they differ from the
 * template's (order-sensitive; deselecting all sends an empty list) and
 * the enrollment hosts shown. Start as dry run posts to the template's dry-run route with the host only: a
 * dry run starts no follow-ups and enrols no agent. Either way a toast
 * says so and the page moves to the run; `onDone` follows. Once pressed,
 * neither start can be pressed again until a failure, shown here.
 */
export function RunTemplateStartForm({
  org,
  template,
  host,
  showFollowUps = false,
  focusCancel = false,
  onCancel,
  onDone,
}: {
  org: string;
  template: Template;
  /** Narrows the run to this host (the host page's start). */
  host?: { id: string; name: string };
  /** Shows the follow-ups field even for a template without follow-ups. */
  showFollowUps?: boolean;
  focusCancel?: boolean;
  onCancel: () => void;
  onDone: () => void;
}) {
  const t = useT();
  const s = t.runs.start;
  const run = useRunTemplateById(org);
  const dryRun = useDryRunTemplateById(org);
  const preview = useTemplateEnrollment(org, template.id, host?.id);
  const openRun = useOpenStartedRun(org);
  // Frozen at mount: a refetch of the list must not turn an untouched
  // selection into an override.
  const [own] = useState(() => followUpIds(template));
  const [followUps, setFollowUps] = useState(own);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const enrolHosts = preview.data?.enrols ? (preview.data.hosts ?? []) : [];
  const facts: RunStartFact[] = [{ label: s.template, value: <span className="font-mono">{template.name}</span> }];
  if (host) facts.push({ label: s.host, value: <span className="font-mono">{host.name}</span> });
  if (enrolHosts.length > 0) facts.push({ label: s.enrols, value: <span className="font-mono">{enrolHosts.map((h) => h.name).join(', ')}</span> });

  const hasFollowUps = own.length > 0 || showFollowUps;
  const note = (
    <>
      <p>{s.dryRun}</p>
      {own.length > 0 && <p>{s.dryRunNoFollowUps}</p>}
      {enrolHosts.length > 0 && <p>{s.dryRunNoAgents}</p>}
    </>
  );

  async function start(mode: RunStartMode) {
    if (submitting) return;
    setError(null);
    setSubmitting(true);
    try {
      const { jobs } =
        mode === 'dry'
          ? await dryRun.mutateAsync({ id: template.id, hostId: host?.id })
          : await run.mutateAsync({
              id: template.id,
              hostId: host?.id,
              // undefined for a template that enrols nothing: no field is sent.
              enrollHostIds: preview.data?.enrols ? enrolHosts.map((h) => h.id) : undefined,
              followUps: sameIds(followUps, own) ? undefined : followUps,
            });
      await openRun(jobs, mode === 'dry' ? s.dryRunStarted(template.name) : s.started(template.name));
      onDone();
    } catch (err) {
      setSubmitting(false);
      setError(err instanceof Error ? err.message : s.failed);
    }
  }

  return (
    <div className="flex flex-col gap-3">
      <RunStartFacts items={facts} label={s.title(template.name)} />
      <TemplateFacts org={org} template={template} />
      {hasFollowUps && <FollowUpsField org={org} id="run-follow-ups" value={followUps} onChange={setFollowUps} excludeId={template.id} />}
      {preview.isError && (
        <p role="alert" className="text-xs text-destructive">
          {s.previewFailed}
        </p>
      )}
      {error && (
        <p role="alert" className="text-xs text-destructive">
          {error}
        </p>
      )}
      <RunStartActions
        focusCancel={focusCancel}
        onCancel={onCancel}
        onStart={(mode) => void start(mode)}
        busy={submitting}
        // The real start sends the enrollment hosts the preview listed.
        startDisabled={!preview.data}
        note={note}
      />
    </div>
  );
}
