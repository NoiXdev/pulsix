import { CardSaveBar, SettingsCard, SettingsRow } from '../../ui/settings.tsx';
import { Switch } from '../../ui/switch.tsx';
import { Select } from '../../ui/Select.tsx';
import { useToast } from '../../ui/toastContext.ts';
import { useCardForm } from '../../ui/useCardForm.ts';
import { useQueryGuard } from '../../ui/useQueryGuard.tsx';
import {
  useDeviceNotifications,
  useRunRequestNotifications,
  useSetDeviceNotifications,
  useSetRunRequestNotifications,
  type RunRequestNotifyInput,
} from '../../api/hooks/useNotifications.ts';
import { useOncallRotations } from '../../api/hooks/useOncall.ts';
import type { NotifyChannel } from '../../api/types.ts';
import { useT } from '../../i18n/useT.ts';
import { DeliveryWindowFields } from './DeliveryWindowFields.tsx';
import { NO_ROTATION, fromSetting, toInput, type RunRequestNotifyDraft } from './runRequestNotify.ts';

/** RunRequestNotifyCard is the organization's run request notification
 * setting (backlog 2.117): the channels a run request that waits for
 * approval is announced on, optionally the channel an on-call rotation
 * names, and a delivery window like an alert route's. */
export function RunRequestNotifyCard({ org, channels, canWrite }: { org: string; channels: NotifyChannel[]; canWrite: boolean }) {
  const t = useT();
  const setting = useRunRequestNotifications(org);
  const save = useSetRunRequestNotifications(org);
  return (
    <NotifySettingCard
      org={org} channels={channels} canWrite={canWrite} setting={setting} save={save}
      m={t.notifications.runRequests} formId="run-request-notify-form" idPrefix="rrn"
    />
  );
}

/** DeviceNotifyCard is the same setting for devices a rollout link
 * enrolled that wait for approval (backlog 3.137b): batched messages with a
 * link to the waiting list, and one when the list is empty again. */
export function DeviceNotifyCard({ org, channels, canWrite }: { org: string; channels: NotifyChannel[]; canWrite: boolean }) {
  const t = useT();
  const setting = useDeviceNotifications(org);
  const save = useSetDeviceNotifications(org);
  return (
    <NotifySettingCard
      org={org} channels={channels} canWrite={canWrite} setting={setting} save={save}
      m={t.notifications.devices} formId="device-notify-form" idPrefix="dvn"
    />
  );
}

type NotifyMessages = ReturnType<typeof useT>['notifications']['runRequests'];
type SettingQuery = ReturnType<typeof useRunRequestNotifications> | ReturnType<typeof useDeviceNotifications>;
type SettingSave = { mutateAsync: (body: RunRequestNotifyInput) => Promise<unknown>; isPending: boolean };

function NotifySettingCard({
  org,
  channels,
  canWrite,
  setting,
  save,
  m,
  formId,
  idPrefix,
}: {
  org: string;
  channels: NotifyChannel[];
  canWrite: boolean;
  setting: SettingQuery;
  save: SettingSave;
  m: NotifyMessages;
  formId: string;
  idPrefix: string;
}) {
  const rotations = useOncallRotations(org);
  const guard = useQueryGuard(setting);
  if (guard) return guard;
  if (!setting.data) return null;
  const initial = fromSetting(setting.data.notifications);
  const rotationOptions = (rotations.data?.rotations ?? []).map((r) => ({ value: r.id, label: r.name }));
  return (
    <NotifySettingForm
      channels={channels} rotations={rotationOptions} canWrite={canWrite} initial={initial}
      save={save} m={m} formId={formId} idPrefix={idPrefix}
    />
  );
}

type Draft = RunRequestNotifyDraft;

function NotifySettingForm({
  channels,
  rotations,
  canWrite,
  initial,
  save,
  m,
  formId,
  idPrefix,
}: {
  channels: NotifyChannel[];
  rotations: { value: string; label: string }[];
  canWrite: boolean;
  initial: Draft;
  save: SettingSave;
  m: NotifyMessages;
  formId: string;
  idPrefix: string;
}) {
  const toast = useToast();
  const form = useCardForm(initial);
  const { draft, dirty } = form;
  const set = (patch: Partial<Draft>) => form.setDraft((d) => ({ ...d, ...patch }));
  const windowValid = !draft.windowOn || draft.window.days.length > 0;
  const off = draft.channels.length === 0 && draft.rotation === NO_ROTATION;

  async function onSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!canWrite || !windowValid) return;
    try {
      await save.mutateAsync(toInput(draft));
      form.markSaved(draft);
      toast.show(m.saved);
    } catch (err) {
      toast.show(err instanceof Error ? err.message : m.saveFailed, 'destructive');
    }
  }

  return (
    <form id={formId} onSubmit={(e) => void onSubmit(e)}>
      <SettingsCard
        title={m.title}
        description={m.description}
        footer={canWrite ? <CardSaveBar formId={formId} dirty={dirty && windowValid} saving={save.isPending} onDiscard={form.discard} saveLabel={m.save} /> : null}
      >
        <SettingsRow label={m.sendTo} stack>
          <div className="flex flex-wrap gap-3">
            {channels.map((c) => (
              <label key={c.id} className="flex items-center gap-1.5 text-xs">
                <input
                  type="checkbox"
                  checked={draft.channels.includes(c.id)}
                  onChange={() => set({ channels: draft.channels.includes(c.id) ? draft.channels.filter((x) => x !== c.id) : [...draft.channels, c.id].sort() })}
                  disabled={!canWrite}
                />
                {c.name}
                {!c.enabled && <span className="text-muted-foreground">{m.channelDisabled}</span>}
              </label>
            ))}
            {channels.length === 0 && <span className="text-xs text-muted-foreground">{m.addChannelFirst}</span>}
          </div>
          {off && <p className="mt-1.5 text-xs text-muted-foreground">{m.off}</p>}
        </SettingsRow>
        <SettingsRow label={m.rotation} htmlFor={`${idPrefix}-rotation`}>
          <div className="w-60 max-w-full">
            <Select
              id={`${idPrefix}-rotation`}
              portal
              options={[{ value: NO_ROTATION, label: m.noRotation }, ...rotations]}
              value={draft.rotation}
              onChange={(v) => set({ rotation: v })}
              disabled={!canWrite}
            />
          </div>
        </SettingsRow>
        <SettingsRow label={m.windowOnly} htmlFor={`${idPrefix}-window-enabled`} stack>
          <Switch id={`${idPrefix}-window-enabled`} checked={draft.windowOn} onCheckedChange={(windowOn) => set({ windowOn })} disabled={!canWrite} />
          {draft.windowOn && (
            <div className="mt-2 flex flex-col gap-1.5">
              <p className="text-xs text-muted-foreground">{m.windowHint}</p>
              <DeliveryWindowFields idPrefix={`${idPrefix}-window`} legend={m.deliveryWindow} draft={draft.window} onChange={(window) => set({ window })} disabled={!canWrite} />
              {!windowValid && <p className="text-xs text-destructive">{m.pickADay}</p>}
            </div>
          )}
        </SettingsRow>
      </SettingsCard>
    </form>
  );
}
