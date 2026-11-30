import { useState } from 'react';
import { SettingsCard, SettingsPage, SettingsRow } from '../../ui/settings.tsx';
import { Select } from '../../ui/Select.tsx';
import { Segmented } from '../../ui/segmented.tsx';
import { QueryLoading } from '../../ui/QueryState.tsx';
import { useToast } from '../../ui/toastContext.ts';
import {
  useNotificationSettings,
  useSetNotificationCell,
  type NotifyCell,
  type NotifyKind,
  type NotifyOrg,
  type NotifyScope,
  type NotifyValue,
  type SetNotifyCell,
} from '../../api/hooks/usePersonalNotifications.ts';
import { useT } from '../../i18n/useT.ts';
import { RecentMailsCard } from './RecentMailsCard.tsx';
import { PushCard } from '../push/PushCard.tsx';
import { RecentPushesCard } from '../push/RecentPushesCard.tsx';

const PERSON = 'person';
const WHOLE_ORG = '';

/**
 * NotificationsPage is My account > Notifications (backlog 4.44a): the
 * person's own notification matrix. The person picks where a setting
 * applies — all organizations, one organization or, for alerts, one of its
 * monitoring groups — and sets each event per delivery kind to on, off or
 * inherit; every row shows the value in effect there and the layer it
 * comes from. Delivery kinds this installation does not deliver are not
 * shown (R4). A kind that cannot deliver right now — e-mail without the
 * installation's mail settings — is shown, says so and stays off (4.44b
 * R6): only "on" is locked, so a person can still turn a cell off or back
 * to inherit (fix round 1, F6); with e-mail delivered, the person's recent e-mails are listed below.
 * With browser push available (4.44c), the browsers card and the recent
 * browser notifications are shown too.
 * Each change saves at once.
 */
export function NotificationsPage() {
  const t = useT();
  const s = t.inbox.settings;
  const toast = useToast();
  const settings = useNotificationSettings();
  const setCell = useSetNotificationCell();
  const [scope, setScope] = useState(PERSON);
  const [group, setGroup] = useState(WHOLE_ORG);

  if (settings.isError) {
    return (
      <SettingsPage title={s.title} description={s.description}>
        <p role="alert" className="rounded-md border border-destructive/40 px-3 py-2 text-xs text-destructive">
          {s.loadFailed}
        </p>
      </SettingsPage>
    );
  }
  if (!settings.data) return <QueryLoading />;

  const doc = settings.data;
  const orgs = doc.orgs ?? [];
  const available = (doc.kinds ?? []).filter((k) => k.available);
  const kinds = available.map((k) => k.kind);
  const notReady = new Set<NotifyKind>(available.filter((k) => !k.ready).map((k) => k.kind));
  const org = orgs.find((o) => o.id === scope);
  const groups = org?.groups ?? [];
  const chosenGroup = groups.find((g) => g.id === group);
  const view: NotifyScope = chosenGroup ? chosenGroup.scope : org ? org.scope : doc.person;

  function sourceLabel(cell: NotifyCell, o: NotifyOrg | undefined): string {
    if (cell.source === 'user_group') {
      const name = o?.groups?.find((g) => g.id === cell.source_group_id)?.name ?? '';
      return s.sources.user_group(name);
    }
    return s.sources[cell.source];
  }

  function change(event: NotifyCell['event'], kind: NotifyKind, value: NotifyValue) {
    const body: SetNotifyCell = { scope: 'person', event, kind, value };
    if (org) {
      body.scope = chosenGroup ? 'group' : 'org';
      body.org_id = org.id;
      if (chosenGroup) body.group_id = chosenGroup.id;
    }
    setCell.mutate(body, { onError: () => toast.show(s.saveFailed, 'destructive') });
  }

  const scopeOptions = [{ value: PERSON, label: s.allOrgs }, ...orgs.map((o) => ({ value: o.id, label: o.name }))];
  const groupOptions = [{ value: WHOLE_ORG, label: s.orgDefault }, ...groups.map((g) => ({ value: g.id, label: g.name }))];

  return (
    <SettingsPage title={s.title} description={s.description}>
      {orgs.length === 0 ? (
        <p className="text-[13px] text-muted-foreground">{s.noOrgs}</p>
      ) : (
        <>
          {[...notReady].map((kind) => (
            <p key={kind} role="note" className="rounded-md border border-border px-3 py-2 text-[13px] text-muted-foreground">
              {s.notReady[kind]}
            </p>
          ))}
          <SettingsCard title={s.scopeTitle}>
            <SettingsRow label={s.scope} htmlFor="notify-scope">
              <div className="w-64">
                <Select
                  portal
                  id="notify-scope"
                  options={scopeOptions}
                  value={scope}
                  onChange={(v) => {
                    setScope(v);
                    setGroup(WHOLE_ORG);
                  }}
                />
              </div>
            </SettingsRow>
            {org && groups.length > 0 && (
              <SettingsRow label={s.group} htmlFor="notify-group" help={s.groupHint}>
                <div className="w-64">
                  <Select portal id="notify-group" options={groupOptions} value={group} onChange={setGroup} />
                </div>
              </SettingsRow>
            )}
          </SettingsCard>

          <SettingsCard title={chosenGroup ? chosenGroup.name : org ? org.name : s.allOrgs}>
            {(view.events ?? []).length === 0 ? (
              <p className="border-t border-border px-5 py-4 text-[13px] text-muted-foreground">{s.noEvents}</p>
            ) : (
              (view.events ?? []).map((event) => {
                const cells = (view.cells ?? []).filter((c) => c.event === event);
                const hint = s.eventHints[event];
                return (
                  <SettingsRow
                    key={event}
                    label={s.events[event as keyof typeof s.events]}
                    help={
                      <>
                        {hint && <span className="block">{hint}</span>}
                        {cells.map((c) => (
                          <span key={c.kind} className="block" data-testid={`effective-${event}-${c.kind}`}>
                            {kinds.length > 1 ? `${s.kinds[c.kind]}: ` : ''}
                            {notReady.has(c.kind) ? s.notReadyEffective : s.effective(c.effective, sourceLabel(c, org))}
                          </span>
                        ))}
                      </>
                    }
                  >
                    <div className="flex flex-wrap gap-3">
                      {kinds.map((kind) => {
                        const cell = cells.find((c) => c.kind === kind);
                        if (!cell) return null;
                        return (
                          <Segmented
                            key={kind}
                            label={s.kinds[kind]}
                            accessibleLabel={`${s.kinds[kind]}: ${s.events[event as keyof typeof s.events]}`}
                            options={[
                              { value: 'on', label: s.values.on, disabled: notReady.has(kind) },
                              { value: 'off', label: s.values.off },
                              { value: 'inherit', label: s.values.inherit },
                            ]}
                            value={cell.value}
                            disabled={setCell.isPending}
                            onChange={(v) => change(cell.event, kind, v)}
                          />
                        );
                      })}
                    </div>
                  </SettingsRow>
                );
              })
            )}
          </SettingsCard>
          {kinds.includes('push') && <PushCard />}
          {kinds.includes('email') && <RecentMailsCard />}
          {kinds.includes('push') && <RecentPushesCard />}
        </>
      )}
    </SettingsPage>
  );
}
