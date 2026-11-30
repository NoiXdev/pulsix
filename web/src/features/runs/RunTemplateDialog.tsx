import { useState } from 'react';
import { Dialog } from '../../ui/dialog.tsx';
import { Label } from '../../ui/label.tsx';
import { Select } from '../../ui/Select.tsx';
import { RunStartActions } from '../../ui/run-start.tsx';
import { useTemplates } from '../../api/hooks/useTemplates.ts';
import type { Host } from '../../api/types.ts';
import { useT } from '../../i18n/useT.ts';
import { RunTemplateStartForm } from './start/RunTemplateStartForm.tsx';

/**
 * RunTemplateDialog runs one of the organization's job templates on a
 * single host (backlog 7.76): the host page's and the host row menu's
 * "Run template…". Once a template is chosen the dialog shows what will run
 * and offers Start run, Start as dry run and Cancel (RunTemplateStartForm,
 * backlog 2.150), with the follow-ups for this run. The server narrows the
 * run to the host and refuses it when the host is not among the template's
 * targets or the template is not ready; that message is shown inline and
 * the dialog stays open, so the person can pick another template. On
 * success the page moves to the run view of the first job.
 */
export function RunTemplateDialog({ org, host, onClose }: { org: string; host: Host; onClose: () => void }) {
  const t = useT();
  const templates = useTemplates(org);
  const [templateId, setTemplateId] = useState('');

  const list = templates.data?.templates ?? [];
  const empty = !!templates.data && list.length === 0;
  const chosen = list.find((x) => x.id === templateId);

  return (
    <Dialog open onClose={onClose} title={t.runs.templateRun.title(host.name)}>
      <div className="flex flex-col gap-3">
        <div className="flex flex-col gap-1">
          <Label htmlFor="run-template">{t.runs.templateRun.template}</Label>
          <Select
            id="run-template"
            options={list.map((tpl) => ({ value: tpl.id, label: tpl.name }))}
            value={templateId}
            onChange={setTemplateId}
            placeholder={t.runs.templateRun.choose}
            disabled={empty}
          />
          {empty && <span className="text-[11px] text-muted-foreground">{t.runs.templateRun.none}</span>}
        </div>
        {chosen ? (
          <RunTemplateStartForm
            key={chosen.id}
            org={org}
            template={chosen}
            host={{ id: host.id, name: host.name }}
            showFollowUps
            onCancel={onClose}
            onDone={onClose}
          />
        ) : (
          <RunStartActions onCancel={onClose} onStart={() => undefined} startDisabled dryRunDisabled />
        )}
      </div>
    </Dialog>
  );
}
