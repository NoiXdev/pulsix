import { useSetTemplateNotifications, useTemplateNotifications } from '../../api/hooks/useNotifications.ts';
import { useT } from '../../i18n/useT.ts';
import { NotifyRuleEditor } from '../notifications/NotifyRuleEditor.tsx';
import { RUN_CATEGORIES } from '../notifications/notifyCategory.ts';

/** TemplateNotifications edits a job template's notify rules (backlog
 * 2.72): the channels told about the runs started by hand from it, retries
 * included. A scheduled or webhook run follows its schedule's or trigger's
 * rules instead. Editing needs templates.write and channels.read
 * (canWrite). */
export function TemplateNotifications({ org, templateId, canWrite }: { org: string; templateId: string; canWrite: boolean }) {
  const m = useT().templates.page.settings.notifications;
  const rules = useTemplateNotifications(org, templateId);
  const save = useSetTemplateNotifications(org, templateId);
  return (
    <NotifyRuleEditor
      org={org}
      canWrite={canWrite}
      title={m.title}
      none={m.none}
      hint={m.hint}
      categories={RUN_CATEGORIES}
      rules={rules}
      onSave={save.mutateAsync}
      saving={save.isPending}
    />
  );
}
