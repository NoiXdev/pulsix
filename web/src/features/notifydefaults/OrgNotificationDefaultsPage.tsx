import { useParams } from '@tanstack/react-router';
import { useOrg } from '../../api/hooks/useOrgs.ts';
import { useOrgNotificationDefaults, useSetOrgNotificationDefault } from '../../api/hooks/useNotificationDefaults.ts';
import { may } from '../../lib/roles.ts';
import { SettingsPage } from '../../ui/settings.tsx';
import { QueryLoading } from '../../ui/QueryState.tsx';
import { useQueryGuard } from '../../ui/useQueryGuard.tsx';
import { useToast } from '../../ui/toastContext.ts';
import { useT } from '../../i18n/useT.ts';
import { ReadOnlyNote } from '../settings/ReadOnlyNote.tsx';
import { DefaultsMatrix } from './DefaultsMatrix.tsx';

/**
 * OrgNotificationDefaultsPage is Settings > Notification defaults (backlog
 * 4.44d): the organization's defaults for what reaches its members
 * personally — on, off or the installation's value per event and delivery
 * kind. Every member sees them; an administrator (org.manage) changes
 * them, each change saved at once. A default never binds anyone: each
 * member's own setting wins.
 */
export function OrgNotificationDefaultsPage() {
  const { org } = useParams({ strict: false }) as { org: string };
  const t = useT();
  const d = t.notifyDefaults;
  const toast = useToast();
  const orgInfo = useOrg(org);
  const defaults = useOrgNotificationDefaults(org);
  const save = useSetOrgNotificationDefault(org);

  // The page needs both the defaults and the caller's role there; either
  // failing shows its error instead of waiting forever.
  const orgGuard = useQueryGuard(orgInfo);
  const guard = useQueryGuard(defaults);
  if (orgGuard) return orgGuard;
  if (guard) return guard;
  if (!defaults.data || !orgInfo.data) return <QueryLoading />;
  const canWrite = may(orgInfo.data.org.role, 'org.manage');

  return (
    <SettingsPage title={d.org.title} description={d.org.description}>
      <DefaultsMatrix
        title={d.org.matrixTitle}
        doc={defaults.data}
        allowInherit
        emailHint={d.org.emailHint}
        pushHint={d.org.pushHint}
        canWrite={canWrite}
        saving={save.isPending}
        footer={canWrite ? undefined : <ReadOnlyNote>{d.org.readOnly}</ReadOnlyNote>}
        onChange={(event, kind, value) => save.mutate({ event, kind, value }, { onError: () => toast.show(d.saveFailed, 'destructive') })}
      />
    </SettingsPage>
  );
}
