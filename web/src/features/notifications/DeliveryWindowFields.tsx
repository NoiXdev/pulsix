import { Input } from '../../ui/input.tsx';
import { Label } from '../../ui/label.tsx';
import { TimeField } from '../../ui/TimeField.tsx';
import { WEEKDAYS, type Weekday, type WindowDraft } from './alertRoute.ts';
import { useT } from '../../i18n/useT.ts';

/** DeliveryWindowFields edits a delivery window as weekdays plus a
 * from/until pair and a time zone ({@link WindowDraft}): an alert route's
 * window and the run request notifications' (backlog 2.117) share it.
 * idPrefix keeps the field ids unique on a page. */
export function DeliveryWindowFields({
  idPrefix,
  legend,
  draft,
  onChange,
  disabled,
}: {
  idPrefix: string;
  legend: string;
  draft: WindowDraft;
  onChange: (draft: WindowDraft) => void;
  disabled?: boolean;
}) {
  const m = useT().notifications;
  const toggle = (day: Weekday) =>
    onChange({ ...draft, days: draft.days.includes(day) ? draft.days.filter((d) => d !== day) : [...draft.days, day] });
  return (
    <fieldset className="flex flex-col gap-2 rounded-md border border-border p-2.5" disabled={disabled}>
      <legend className="px-1 text-[11px] font-medium text-muted-foreground">{legend}</legend>
      <div className="flex flex-wrap gap-3">
        {WEEKDAYS.map((day) => (
          <label key={day} className="flex items-center gap-1.5 text-xs">
            <input type="checkbox" checked={draft.days.includes(day)} onChange={() => toggle(day)} />
            {m.weekdayShort[day]}
          </label>
        ))}
      </div>
      <div className="grid grid-cols-3 gap-2">
        <div className="flex flex-col gap-1">
          <Label htmlFor={`${idPrefix}-from`}>{m.from}</Label>
          <TimeField id={`${idPrefix}-from`} value={draft.from} onChange={(v) => onChange({ ...draft, from: v })} required disabled={disabled} />
        </div>
        <div className="flex flex-col gap-1">
          <Label htmlFor={`${idPrefix}-until`}>{m.until}</Label>
          <TimeField id={`${idPrefix}-until`} value={draft.until} onChange={(v) => onChange({ ...draft, until: v })} required disabled={disabled} />
        </div>
        <div className="flex flex-col gap-1">
          <Label htmlFor={`${idPrefix}-tz`}>{m.timezone}</Label>
          <Input id={`${idPrefix}-tz`} className="font-mono" value={draft.timezone} onChange={(e) => onChange({ ...draft, timezone: e.target.value })} />
        </div>
      </div>
    </fieldset>
  );
}
