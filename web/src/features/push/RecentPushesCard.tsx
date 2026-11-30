import { SettingsCard } from '../../ui/settings.tsx';
import { Pill, type Tone } from '../../ui/badge.tsx';
import { useNotificationPushes } from '../../api/hooks/usePush.ts';
import { useFormat } from '../../i18n/format.ts';
import { useT } from '../../i18n/useT.ts';

const TONES: Record<string, Tone> = { pending: 'accent', sent: 'ok', failed: 'crit', skipped: 'unknown', cancelled: 'unknown' };

/**
 * RecentPushesCard is the person's own log of browser notifications
 * (backlog 4.44c R18): when each was queued, its line, the browser it went
 * to and whether it went; never why a send failed.
 */
export function RecentPushesCard() {
  const t = useT();
  const l = t.push.log;
  const fmt = useFormat();
  const pushes = useNotificationPushes(true);
  const list = pushes.data?.pushes ?? [];

  return (
    <SettingsCard title={l.title} description={l.description}>
      {pushes.isError ? (
        <p role="alert" className="border-t border-border px-5 py-4 text-[13px] text-destructive">
          {l.loadFailed}
        </p>
      ) : list.length === 0 ? (
        <p className="border-t border-border px-5 py-4 text-[13px] text-muted-foreground">{pushes.isPending ? '…' : l.empty}</p>
      ) : (
        <ul aria-label={l.title} className="divide-y divide-border border-t border-border">
          {list.map((x) => (
            <li key={x.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-5 py-3 text-[13px]">
              <time dateTime={x.created_at} className="w-36 shrink-0 text-muted-foreground tabular-nums">
                {fmt.dateTime(x.created_at, { dateStyle: 'short', timeStyle: 'short' })}
              </time>
              <span className="min-w-0 flex-1 truncate" title={x.text || undefined}>
                {x.text ? `${x.org_name}: ${x.text}` : l.hidden}
              </span>
              <span className="text-muted-foreground">{t.push.name(x.browser || t.push.unknownBrowser, x.system)}</span>
              <span title={l.hints[x.status]}>
                <Pill tone={TONES[x.status] ?? 'unknown'}>{l.status[x.status] ?? x.status}</Pill>
              </span>
            </li>
          ))}
        </ul>
      )}
    </SettingsCard>
  );
}
