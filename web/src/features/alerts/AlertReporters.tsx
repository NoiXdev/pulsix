import type { AlertReporter } from '../../api/types.ts';
import { useT } from '../../i18n/useT.ts';
import { Pill, type Tone } from '../../ui/badge.tsx';

const TONE: Record<string, Tone> = { ok: 'ok', warn: 'warn', crit: 'crit', unknown: 'unknown' };

/** AlertReporters is "which node reports what" about a cluster alert or a
 * node's member alert (backlog 3.133a): every node's current state of the
 * alert's item and metric, as the alert detail reads it now. */
export function AlertReporters({ reporters }: { reporters: AlertReporter[] }) {
  const t = useT();
  const r = t.alerts.reporters;
  return (
    <div className="mb-3 flex flex-col gap-1" data-testid="alert-reporters">
      <span className="text-[11px] font-semibold tracking-wide text-muted-foreground uppercase">{r.title}</span>
      {reporters.length === 0 && <p className="text-xs text-muted-foreground">{r.none}</p>}
      {reporters.length > 0 && (
        <ul className="flex flex-col gap-1 text-xs">
          {reporters.map((rep) => (
            <li key={rep.host_id} className="flex items-center gap-2">
              <span className="min-w-[6rem] truncate font-medium">{rep.node}</span>
              <Pill tone={TONE[rep.state] ?? 'unknown'}>{t.alerts.state[rep.state]}</Pill>
              <span className="truncate text-muted-foreground">{rep.label ?? (rep.value == null ? '' : String(rep.value))}</span>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
