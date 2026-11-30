import { SettingsCard } from '../../ui/settings.tsx';
import { Pill, type Tone } from '../../ui/badge.tsx';
import { useNotificationMails } from '../../api/hooks/usePersonalNotifications.ts';
import { useFormat } from '../../i18n/format.ts';
import { useT } from '../../i18n/useT.ts';

const TONES: Record<string, Tone> = { pending: 'accent', sent: 'ok', failed: 'crit', skipped: 'unknown', cancelled: 'unknown' };

/**
 * RecentMailsCard is the person's own log of notification e-mails
 * (backlog 4.44b): when each was queued, its subject, its organization and
 * whether it went. It never shows why a send failed: the mail server's
 * reply is the administrator's business. A skipped mail has no subject
 * (the person can no longer see what it was about, fix round 1, F1) and
 * reads as a neutral line.
 */
export function RecentMailsCard() {
  const t = useT();
  const m = t.inbox.settings.mails;
  const fmt = useFormat();
  const mails = useNotificationMails(true);
  const list = mails.data?.mails ?? [];

  return (
    <SettingsCard title={m.title} description={m.description}>
      {mails.isError ? (
        <p role="alert" className="border-t border-border px-5 py-4 text-[13px] text-destructive">
          {m.loadFailed}
        </p>
      ) : list.length === 0 ? (
        <p className="border-t border-border px-5 py-4 text-[13px] text-muted-foreground">{mails.isPending ? '…' : m.empty}</p>
      ) : (
        <ul aria-label={m.title} className="divide-y divide-border border-t border-border">
          {list.map((mail) => (
            <li key={mail.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-5 py-3 text-[13px]">
              <time dateTime={mail.created_at} className="w-36 shrink-0 text-muted-foreground tabular-nums">
                {fmt.dateTime(mail.created_at, { dateStyle: 'short', timeStyle: 'short' })}
              </time>
              <span className="min-w-0 flex-1 truncate" title={mail.subject || undefined}>
                {mail.subject || m.hiddenSubject}
              </span>
              <span title={m.hints[mail.status]}>
                <Pill tone={TONES[mail.status] ?? 'unknown'}>{m.status[mail.status] ?? mail.status}</Pill>
              </span>
            </li>
          ))}
        </ul>
      )}
    </SettingsCard>
  );
}
