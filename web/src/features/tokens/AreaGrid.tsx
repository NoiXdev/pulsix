import { useT } from '../../i18n/useT.ts';
import { roleLabel } from '../../i18n/roleLabel.ts';
import {
  ACTIVITY_AREA,
  AREA_ROWS,
  AUTOMATION_AREA,
  CREDENTIALS_AREA,
  DEVICES_AREA,
  MONITORING_WRITE_AREA,
  areaAllowed,
  toggleArea,
  type Area,
} from './areas.ts';

const CELL = 'px-3 py-1.5';

/**
 * AreaGrid is the assistant token's area choice: one row per subject with a
 * read and a write checkbox (for Jobs the second one requests runs, for
 * Monitoring it handles alerts), and the credential names, the activity
 * log, asking for schedules and changing monitoring groups on their own,
 * and on a personal token approving waiting devices. Each area has a
 * one-line description under its label.
 * Ticking write ticks read, unticking read unticks write; an area the chosen
 * role cannot cover is disabled, and a line under the grid says why.
 * `extras` are the member's extra permissions the personal token carries
 * (backlog 2.152): devices.approve opens its area below operator.
 */
export function AreaGrid({
  role,
  value,
  onChange,
  error,
  personal = false,
  extras = [],
}: {
  role: string;
  value: Area[];
  onChange: (areas: Area[]) => void;
  error?: string;
  /** A personal token's grid also offers the areas only it can hold. */
  personal?: boolean;
  extras?: readonly string[];
}) {
  const t = useT();
  const a = t.tokens.areas;
  const held = new Set(value);
  const shown: Area[] = [
    ...AREA_ROWS.flatMap((r) => [r.read, r.write]),
    MONITORING_WRITE_AREA,
    CREDENTIALS_AREA,
    ACTIVITY_AREA,
    AUTOMATION_AREA,
    ...(personal ? [DEVICES_AREA] : []),
  ];
  const anyDisabled = shown.some((area) => !areaAllowed(role, area, extras));

  function box(area: Area, label: string, descId: string) {
    const allowed = areaAllowed(role, area, extras);
    return (
      <input
        type="checkbox"
        aria-label={label}
        checked={held.has(area) && allowed}
        disabled={!allowed}
        aria-describedby={allowed ? descId : `${descId} token_areas_role_hint`}
        onChange={(e) => onChange(toggleArea(value, area, e.target.checked))}
      />
    );
  }

  return (
    <fieldset className="flex flex-col gap-1.5" aria-describedby="token_areas_hint">
      <legend className="mb-1.5 text-xs font-semibold">{a.legend}</legend>
      <table className="w-full rounded-md border border-border text-xs">
        <thead className="text-[11px] font-semibold tracking-wide text-muted-foreground uppercase">
          <tr className="border-b border-border">
            <th className={`${CELL} text-left`}>{a.area}</th>
            <th className={`${CELL} w-24 text-center`}>{a.read}</th>
            <th className={`${CELL} w-28 text-center`}>{a.write}</th>
          </tr>
        </thead>
        <tbody>
          {AREA_ROWS.map((row) => {
            const name = a.rows[row.key];
            const second = row.key === 'jobs' ? a.request : row.key === 'monitoring' ? a.handle : a.write;
            return (
              <tr key={row.key} className="border-b border-border last:border-b-0">
                <td className={CELL}>
                  {name}
                  <span id={`token_area_${row.key}`} className="block text-[11px] font-normal text-muted-foreground">
                    {a.descriptions[row.key]}
                  </span>
                </td>
                <td className={`${CELL} text-center`}>{box(row.read, a.cell(name, a.read), `token_area_${row.key}`)}</td>
                <td className={`${CELL} text-center`}>
                  {row.key === 'jobs' ? (
                    <label className="inline-flex items-center gap-1.5">
                      {box(row.write, a.cell(name, second), `token_area_${row.key}`)}
                      <span aria-hidden="true" className="text-[11px] text-muted-foreground">
                        {a.request}
                      </span>
                    </label>
                  ) : (
                    box(row.write, a.cell(name, second), `token_area_${row.key}`)
                  )}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
      <label className="flex items-center gap-2 text-xs">
        {box(MONITORING_WRITE_AREA, a.monitoringWrite, 'token_area_monitoring_write')}
        <span>
          <span aria-hidden="true">{a.monitoringWrite}</span>
          <span id="token_area_monitoring_write" className="block text-[11px] text-muted-foreground">
            {a.descriptions.monitoringWrite}
          </span>
        </span>
      </label>
      <label className="flex items-center gap-2 text-xs">
        {box(CREDENTIALS_AREA, a.credentials, 'token_area_credentials')}
        <span>
          <span aria-hidden="true">{a.credentials}</span>
          <span id="token_area_credentials" className="block text-[11px] text-muted-foreground">{a.descriptions.credentials}</span>
        </span>
      </label>
      <label className="flex items-center gap-2 text-xs">
        {box(ACTIVITY_AREA, a.activity, 'token_area_activity')}
        <span>
          <span aria-hidden="true">{a.activity}</span>
          <span id="token_area_activity" className="block text-[11px] text-muted-foreground">{a.descriptions.activity}</span>
        </span>
      </label>
      <label className="flex items-center gap-2 text-xs">
        {box(AUTOMATION_AREA, a.automation, 'token_area_automation')}
        <span>
          <span aria-hidden="true">{a.automation}</span>
          <span id="token_area_automation" className="block text-[11px] text-muted-foreground">
            {a.descriptions.automation}
          </span>
        </span>
      </label>
      {personal && (
        <label className="flex items-center gap-2 text-xs">
          {box(DEVICES_AREA, a.devices, 'token_area_devices')}
          <span>
            <span aria-hidden="true">{a.devices}</span>
            <span id="token_area_devices" className="block text-[11px] text-muted-foreground">
              {a.descriptions.devices}
            </span>
          </span>
        </label>
      )}
      <span id="token_areas_hint" className="text-[11px] text-muted-foreground">
        {a.writeHint}
      </span>
      {anyDisabled && (
        <span id="token_areas_role_hint" className="text-[11px] text-muted-foreground">
          {a.roleHint(roleLabel(t, role))}
        </span>
      )}
      {error && (
        <span role="alert" className="text-[11px] text-destructive">
          {error}
        </span>
      )}
    </fieldset>
  );
}
