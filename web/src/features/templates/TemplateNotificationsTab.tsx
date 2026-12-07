import type { Template } from '../../api/types.ts';
import { useT } from '../../i18n/useT.ts';
import { may } from '../../lib/roles.ts';
import { OrgRunRulesList } from '../notifications/OrgRunRulesList.tsx';
import { TemplateNotifications } from './TemplateNotifications.tsx';

/**
 * TemplateNotificationsTab is the template page's Notifications tab
 * (backlog 2.157): the template's own rules, each for all its runs or the
 * manual ones only, editable with `templates.write` and `channels.read`;
 * a line that schedules and webhook triggers notify on top; and, with
 * `channels.read`, the organization's run rules, which also apply, read-only.
 */
export function TemplateNotificationsTab({ org, template, role }: { org: string; template: Template; role: string }) {
  const m = useT().templates.page.notifications;
  const canReadChannels = may(role, 'channels.read');
  return (
    <div className="flex max-w-3xl flex-col gap-6">
      <TemplateNotifications org={org} templateId={template.id} canWrite={may(role, 'templates.write') && canReadChannels} />
      <p className="text-xs text-muted-foreground">{m.onTop}</p>
      {canReadChannels && <OrgRunRulesList org={org} />}
    </div>
  );
}
