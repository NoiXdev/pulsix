import { useState } from 'react';
import { Link, useParams } from '@tanstack/react-router';
import { Play } from 'lucide-react';
import { Button } from '../../ui/button.tsx';
import { buttonClass } from '../../ui/buttonStyles.ts';
import { Dialog } from '../../ui/dialog.tsx';
import { Label } from '../../ui/label.tsx';
import { Select } from '../../ui/Select.tsx';
import { RunStartActions } from '../../ui/run-start.tsx';
import type { Template } from '../../api/types.ts';
import { useT } from '../../i18n/useT.ts';
import { RunTemplateStartForm } from '../runs/start/RunTemplateStartForm.tsx';

/**
 * RunPlaybookButton is the playbook page's Run…: a playbook runs through a
 * job template, which brings the hosts, credentials and variables. It
 * always opens a dialog, so one click never starts a run: the person picks
 * the template (the only one already chosen), and the same dialog then
 * shows what will run and offers Start run, Start as dry run and Cancel
 * (RunTemplateStartForm, backlog 2.150); with none the dialog says so and
 * links to creating a template with this playbook chosen. While the page's
 * draft is dirty the dialog says that the saved version runs, without the
 * unsaved changes.
 */
export function RunPlaybookButton({
  org,
  playbookId,
  name,
  templates,
  describedBy,
  dirty,
  canCreateTemplate,
}: {
  org: string;
  playbookId: string;
  name: string;
  /** Undefined while they are read (or when they cannot be): the button waits. */
  templates: readonly Template[] | undefined;
  /** The id of the line that says why the button is disabled. */
  describedBy?: string;
  /** The page's draft differs from the saved playbook. */
  dirty: boolean;
  canCreateTemplate: boolean;
}) {
  const t = useT();
  const [picking, setPicking] = useState(false);

  return (
    <>
      <Button disabled={!templates} aria-describedby={describedBy} onClick={() => setPicking(true)}>
        <Play size={14} /> {t.playbooks.page.run}
      </Button>
      {picking && templates && (
        <RunDialog
          org={org}
          playbookId={playbookId}
          name={name}
          templates={templates}
          dirty={dirty}
          canCreateTemplate={canCreateTemplate}
          onClose={() => setPicking(false)}
        />
      )}
    </>
  );
}

function RunDialog({
  org,
  playbookId,
  name,
  templates,
  dirty,
  canCreateTemplate,
  onClose,
}: {
  org: string;
  playbookId: string;
  name: string;
  templates: readonly Template[];
  dirty: boolean;
  canCreateTemplate: boolean;
  onClose: () => void;
}) {
  const t = useT();
  const d = t.playbooks.page.runDialog;
  const { org: routeOrg } = useParams({ strict: false }) as { org?: string };
  const [id, setId] = useState(templates.length === 1 ? templates[0].id : '');
  const chosen = templates.find((x) => x.id === id);

  if (templates.length === 0) {
    return (
      <Dialog open onClose={onClose} title={d.title(name)}>
        <div className="flex flex-col gap-4">
          <p className="text-[13px] text-muted-foreground">{d.none}</p>
          <div className="flex justify-end gap-2">
            <Button onClick={onClose}>{t.common.cancel}</Button>
            {canCreateTemplate && (
              <Link to="/o/$org/templates" params={{ org: routeOrg ?? org }} search={{ create: playbookId }} className={buttonClass('primary')}>
                {d.create}
              </Link>
            )}
          </div>
        </div>
      </Dialog>
    );
  }

  return (
    <Dialog open onClose={onClose} title={d.title(name)}>
      <div className="flex flex-col gap-4">
        <div className="flex flex-col gap-1">
          <Label htmlFor="run-playbook-template">{d.template}</Label>
          <Select id="run-playbook-template" options={templates.map((tpl) => ({ value: tpl.id, label: tpl.name }))} value={id} onChange={setId} placeholder={d.choose} />
        </div>
        {dirty && <p className="text-[13px] text-muted-foreground">{d.savedRuns}</p>}
        {chosen ? (
          <RunTemplateStartForm key={chosen.id} org={org} template={chosen} focusCancel={templates.length === 1} onCancel={onClose} onDone={onClose} />
        ) : (
          <RunStartActions onCancel={onClose} onStart={() => undefined} startDisabled dryRunDisabled />
        )}
      </div>
    </Dialog>
  );
}
