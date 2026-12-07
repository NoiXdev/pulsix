import { useSetTriggerNotifications, useTriggerNotifications } from '../../api/hooks/useNotifications.ts';
import { useT } from '../../i18n/useT.ts';
import { NotifyRuleEditor } from '../notifications/NotifyRuleEditor.tsx';
import { RUN_CATEGORIES } from '../notifications/notifyCategory.ts';

/** TriggerNotifications edits a webhook trigger's notify rules (backlog
 * 2.72): the channels told about the runs it starts, by outcome. Editing
 * needs the trigger's write permission and channels.read (canWrite). */
export function TriggerNotifications({ org, triggerId, canWrite }: { org: string; triggerId: string; canWrite: boolean }) {
  const m = useT().triggers.notifications;
  const rules = useTriggerNotifications(org, triggerId);
  const save = useSetTriggerNotifications(org, triggerId);
  return (
    <NotifyRuleEditor
      org={org}
      canWrite={canWrite}
      title={m.title}
      none={m.none}
      hint={m.hint}
      categories={RUN_CATEGORIES}
      rules={rules}
      onSave={(next) => save.mutateAsync(next)}
      saving={save.isPending}
    />
  );
}
