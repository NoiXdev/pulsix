import { useSetTemplateNotifications, useTemplateNotifications } from '../../api/hooks/useNotifications.ts';
import { useT } from '../../i18n/useT.ts';
import { NotifyRuleEditor, type RowChoice } from '../notifications/NotifyRuleEditor.tsx';
import { RUN_CATEGORIES } from '../notifications/notifyCategory.ts';

/** TemplateNotifications edits a job template's notify rules (backlog
 * 2.72, 2.157): the channels told about its runs, each rule's channel for
 * all runs of the template or only the ones started by hand ("Applies
 * to"), retries included. A new rule covers all runs. Editing needs
 * templates.write and channels.read (canWrite). */
export function TemplateNotifications({ org, templateId, canWrite }: { org: string; templateId: string; canWrite: boolean }) {
  const m = useT().templates.page.notifications;
  const rules = useTemplateNotifications(org, templateId);
  const save = useSetTemplateNotifications(org, templateId);
  const allRuns = new Set(rules.data?.all_runs ?? []);
  const stored: Record<string, string> = {};
  for (const r of rules.data?.rules ?? []) for (const c of r.channels ?? []) stored[c.id] = allRuns.has(c.id) ? 'all' : 'manual';
  const rowChoice: RowChoice = {
    label: m.appliesTo,
    options: [
      { value: 'all', label: m.allRuns },
      { value: 'manual', label: m.manualOnly },
    ],
    stored,
    fallback: 'all',
  };
  return (
    <NotifyRuleEditor
      org={org}
      canWrite={canWrite}
      title={m.title}
      none={m.none}
      hint={m.hint}
      categories={RUN_CATEGORIES}
      rules={rules}
      rowChoice={rowChoice}
      onSave={(next, choices) => save.mutateAsync({ rules: next, all_runs: Object.keys(choices).filter((c) => choices[c] === 'all') })}
      saving={save.isPending}
    />
  );
}
