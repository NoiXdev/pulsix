import { useOrgRunNotifications, useSetOrgRunNotifications } from '../../api/hooks/useNotifications.ts';
import { useT } from '../../i18n/useT.ts';
import { NotifyRuleEditor } from './NotifyRuleEditor.tsx';
import { RUN_CATEGORIES } from './notifyCategory.ts';

/** RunRulesCard edits the organization's run rules (backlog 2.157): the
 * channels told about every run of every template, by outcome. Editing
 * needs channels.write (canWrite). */
export function RunRulesCard({ org, canWrite }: { org: string; canWrite: boolean }) {
  const m = useT().notifications.runRules;
  const rules = useOrgRunNotifications(org);
  const save = useSetOrgRunNotifications(org);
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
