import {
  useInstallationNotificationDefaults,
  useSetInstallationNotificationDefault,
} from '../../api/hooks/useNotificationDefaults.ts';
import { SettingsPage } from '../../ui/settings.tsx';
import { QueryLoading } from '../../ui/QueryState.tsx';
import { useQueryGuard } from '../../ui/useQueryGuard.tsx';
import { useToast } from '../../ui/toastContext.ts';
import { useT } from '../../i18n/useT.ts';
import { DefaultsMatrix } from './DefaultsMatrix.tsx';

/**
 * InstanceNotificationDefaultsPage is the installation's notification
 * defaults (backlog 4.44d), for instance administrators: the base layer of
 * the personal notification matrix, on or off per event and delivery kind.
 * Like the language and mail settings it is filed under an organization's
 * Settings for navigation only; organizations and persons may override
 * every cell.
 */
export function InstanceNotificationDefaultsPage() {
  const t = useT();
  const d = t.notifyDefaults;
  const toast = useToast();
  const defaults = useInstallationNotificationDefaults();
  const save = useSetInstallationNotificationDefault();

  const guard = useQueryGuard(defaults);
  if (guard) return guard;
  if (!defaults.data) return <QueryLoading />;

  return (
    <SettingsPage title={d.instance.title} description={d.instance.description}>
      <DefaultsMatrix
        title={d.instance.matrixTitle}
        doc={defaults.data}
        allowInherit={false}
        emailHint={d.instance.emailHint}
        pushHint={d.instance.pushHint}
        canWrite
        saving={save.isPending}
        onChange={(event, kind, value) => save.mutate({ event, kind, value }, { onError: () => toast.show(d.saveFailed, 'destructive') })}
      />
    </SettingsPage>
  );
}
