import type { ReactNode } from 'react';
import { SettingsCard, SettingsRow } from '../../ui/settings.tsx';
import { Segmented } from '../../ui/segmented.tsx';
import type { NotifyDefaults, SetNotifyDefault } from '../../api/hooks/useNotificationDefaults.ts';
import { useT } from '../../i18n/useT.ts';

type Value = SetNotifyDefault['value'];

export interface DefaultsMatrixProps {
  title: string;
  doc: NotifyDefaults;
  /** The organization layer may inherit the installation's value; the
   * installation is the base layer and has on and off only. */
  allowInherit: boolean;
  canWrite: boolean;
  saving: boolean;
  /** Said above the matrix while the e-mail column is shown: an e-mail
   * default is an administrator's deliberate choice that sends mail to
   * everyone who has not chosen otherwise (controller ruling, 4.44d). */
  emailHint: string;
  /** Said above the matrix while the browser column is shown: a browser
   * default reaches everyone who turned browser notifications on in a
   * browser and has not chosen otherwise (backlog 4.44c R19). */
  pushHint: string;
  footer?: ReactNode;
  onChange: (event: SetNotifyDefault['event'], kind: SetNotifyDefault['kind'], value: Value) => void;
}

/**
 * DefaultsMatrix is one layer of the personal notification defaults
 * (backlog 4.44d): a row per event, a choice per delivery kind, and under
 * each row what a person who set nothing gets and where that comes from.
 * Delivery kinds the installation does not deliver are not shown, as on
 * the person's own page (4.44a R4).
 */
export function DefaultsMatrix({ title, doc, allowInherit, canWrite, saving, emailHint, pushHint, footer, onChange }: DefaultsMatrixProps) {
  const t = useT();
  const s = t.inbox.settings;
  const d = t.notifyDefaults;
  const kinds = (doc.kinds ?? []).filter((k) => k.available).map((k) => k.kind);
  const options: { value: Value; label: string }[] = [
    { value: 'on', label: s.values.on },
    { value: 'off', label: s.values.off },
  ];
  if (allowInherit) options.push({ value: 'inherit', label: s.values.inherit });

  return (
    <SettingsCard title={title} footer={footer}>
      {kinds.includes('email') && (
        <p className="border-t border-border px-5 py-3 text-[12.5px] text-muted-foreground" data-testid="email-default-hint">
          {emailHint}
        </p>
      )}
      {kinds.includes('push') && (
        <p className="border-t border-border px-5 py-3 text-[12.5px] text-muted-foreground" data-testid="push-default-hint">
          {pushHint}
        </p>
      )}
      {(doc.events ?? []).map((event) => {
        const cells = (doc.cells ?? []).filter((c) => c.event === event);
        const label = s.events[event as keyof typeof s.events];
        const hint = event in d.offeredTo ? d.offeredTo[event as keyof typeof d.offeredTo] : undefined;
        return (
          <SettingsRow
            key={event}
            label={label}
            help={
              <>
                {hint && <span className="block">{hint}</span>}
                {cells.map((c) => (
                  <span key={c.kind} className="block" data-testid={`resolves-${event}-${c.kind}`}>
                    {kinds.length > 1 ? `${s.kinds[c.kind]}: ` : ''}
                    {d.resolves(c.effective, c.source === 'org' || c.source === 'installation' ? d.sources[c.source] : c.source)}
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
                    accessibleLabel={`${s.kinds[kind]}: ${label}`}
                    options={options}
                    value={cell.value}
                    disabled={!canWrite || saving}
                    onChange={(v) => onChange(cell.event, kind, v)}
                  />
                );
              })}
            </div>
          </SettingsRow>
        );
      })}
    </SettingsCard>
  );
}
