import { Dialog } from '../../../ui/dialog.tsx';
import type { Template } from '../../../api/types.ts';
import { useT } from '../../../i18n/useT.ts';
import { RunTemplateStartForm } from './RunTemplateStartForm.tsx';

/**
 * RunTemplateConfirmDialog asks before a template runs (backlog 2.150):
 * "Start <template>?" with what will run, the follow-ups for this run and
 * the choice of a dry run (RunTemplateStartForm). Cancel has the focus.
 */
export function RunTemplateConfirmDialog({ org, template, onClose }: { org: string; template: Template; onClose: () => void }) {
  const t = useT();
  return (
    <Dialog open onClose={onClose} title={t.runs.start.title(template.name)}>
      <RunTemplateStartForm org={org} template={template} focusCancel onCancel={onClose} onDone={onClose} />
    </Dialog>
  );
}
