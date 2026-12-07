import { useScheduleNotifications, useSetScheduleNotifications } from '../../api/hooks/useNotifications.ts';
import { useT } from '../../i18n/useT.ts';
import { NotifyRuleEditor } from '../notifications/NotifyRuleEditor.tsx';
import { CATEGORIES } from '../notifications/notifyCategory.ts';

/** ScheduleNotifications edits a schedule's notify rules (spec 2026-09-18
 * §7): every category, skipped and missed occurrences included. */
export function ScheduleNotifications({ org, scheduleId, canWrite }: { org: string; scheduleId: string; canWrite: boolean }) {
  const m = useT().schedules.notifications;
  const rules = useScheduleNotifications(org, scheduleId);
  const save = useSetScheduleNotifications(org, scheduleId);
  return (
    <NotifyRuleEditor org={org} canWrite={canWrite} title={m.title} none={m.none} categories={CATEGORIES} rules={rules} onSave={(next) => save.mutateAsync(next)} saving={save.isPending} />
  );
}
