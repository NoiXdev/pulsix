import { useRef, useState } from 'react';
import { Link, useRouter } from '@tanstack/react-router';
import { Bell, ChevronDown, ChevronRight } from 'lucide-react';
import { Popover } from '../../ui/Popover.tsx';
import {
  useInboxCounts,
  useInboxList,
  useMarkAllRead,
  useMarkRead,
  type InboxItem,
} from '../../api/hooks/usePersonalNotifications.ts';
import { useT } from '../../i18n/useT.ts';
import { useFormat } from '../../i18n/format.ts';
import { cn } from '../../lib/utils.ts';
import { itemHref, itemText } from './itemText.ts';

/**
 * NotificationBell is the bell in the top bar (backlog 1.12a, 4.44a): the
 * person's unread notifications in the organization open in the tab as a
 * badge, a small marker when other organizations have unread ones, and on
 * click the list. Opening an entry marks it read and goes where it links;
 * a summary of a burst opens to its newest entries instead. The list is
 * read only while it is open; the count is polled (R14).
 */
export function NotificationBell({ org, enabled = true }: { org: string; enabled?: boolean }) {
  const t = useT();
  const fmt = useFormat();
  const router = useRouter();
  const anchor = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  const [expanded, setExpanded] = useState<string | null>(null);
  const counts = useInboxCounts(org, { enabled });
  const list = useInboxList(org, open && enabled);
  const markRead = useMarkRead(org);
  const markAll = useMarkAllRead(org);

  const unread = list.data?.unread ?? counts.data?.unread ?? 0;
  const others = list.data?.others ?? counts.data?.others ?? [];
  const label = [unread > 0 ? t.inbox.bell.labelUnread(unread) : t.inbox.bell.label, others.length > 0 ? t.inbox.bell.othersMarker : '']
    .filter(Boolean)
    .join('. ');

  function go(href: string) {
    setOpen(false);
    router.history.push(href);
  }

  function openItem(item: InboxItem) {
    if (!item.read) markRead.mutate(item.id);
    if (item.summary) {
      setExpanded((cur) => (cur === item.id ? null : item.id));
      return;
    }
    go(itemHref(org, item.link));
  }

  return (
    <>
      <button
        ref={anchor}
        type="button"
        aria-label={label}
        title={label}
        aria-haspopup="dialog"
        aria-expanded={open}
        onClick={() => setOpen((o) => !o)}
        className="relative flex h-[34px] w-[34px] items-center justify-center rounded-md border border-border bg-card text-muted-foreground hover:text-foreground"
      >
        <Bell size={16} />
        {unread > 0 && (
          <span
            aria-hidden
            data-testid="bell-count"
            className="absolute -right-1.5 -top-1.5 min-w-[18px] rounded-full bg-destructive px-1 text-center text-[10px] font-semibold leading-[18px] text-destructive-foreground"
          >
            {unread > 99 ? '99+' : unread}
          </span>
        )}
        {others.length > 0 && (
          <span aria-hidden data-testid="bell-others" className="absolute -bottom-0.5 -right-0.5 h-2 w-2 rounded-full border border-card bg-primary" />
        )}
      </button>
      {open && (
        <Popover anchor={anchor} label={t.inbox.bell.title} onClose={() => setOpen(false)}>
          <div className="flex max-h-[70vh] w-[min(380px,90vw)] flex-col gap-1">
            <div className="flex items-center gap-2 px-1.5 pb-1.5 pt-0.5">
              <h2 className="flex-1 text-[13px] font-semibold">{t.inbox.bell.title}</h2>
              <button
                type="button"
                disabled={unread === 0 || markAll.isPending}
                onClick={() => markAll.mutate()}
                className="rounded px-1.5 py-0.5 text-xs text-primary hover:bg-background disabled:cursor-not-allowed disabled:text-muted-foreground"
              >
                {t.inbox.bell.markAllRead}
              </button>
              <Link to="/account/notifications" onClick={() => setOpen(false)} className="rounded px-1.5 py-0.5 text-xs text-muted-foreground hover:bg-background hover:text-foreground">
                {t.inbox.bell.settings}
              </Link>
            </div>
            <div className="min-h-0 overflow-y-auto border-t border-border pt-1">
              {list.isError ? (
                <p role="alert" className="px-2 py-3 text-xs text-destructive">
                  {t.inbox.bell.loadFailed}
                </p>
              ) : list.data && (list.data.items ?? []).length === 0 ? (
                <p className="px-2 py-3 text-xs text-muted-foreground">{t.inbox.bell.empty}</p>
              ) : (
                <ul className="flex flex-col">
                  {(list.data?.items ?? []).map((item) => (
                    <li key={item.id}>
                      <button
                        type="button"
                        aria-expanded={item.summary ? expanded === item.id : undefined}
                        onClick={() => openItem(item)}
                        className="flex w-full items-start gap-2 rounded px-2 py-1.5 text-left hover:bg-background"
                      >
                        <span aria-hidden className={cn('mt-1.5 h-1.5 w-1.5 shrink-0 rounded-full', item.read ? 'bg-transparent' : 'bg-primary')} />
                        <span className="min-w-0 flex-1">
                          <span className={cn('block text-[12.5px]', !item.read && 'font-semibold')}>{itemText(t.inbox, item)}</span>
                          <span className="block text-[11px] text-muted-foreground">{fmt.relative(item.updated_at)}</span>
                        </span>
                        {item.summary &&
                          (expanded === item.id ? <ChevronDown size={14} className="mt-1 shrink-0" /> : <ChevronRight size={14} className="mt-1 shrink-0" />)}
                        {!item.read && <span className="sr-only">{t.inbox.bell.unread}</span>}
                      </button>
                      {item.summary && expanded === item.id && (
                        <ul className="mb-1 ml-5 flex flex-col border-l border-border pl-2">
                          {(item.children ?? []).map((c) => (
                            <li key={c.id}>
                              <button
                                type="button"
                                onClick={() => go(itemHref(org, c.link))}
                                className="w-full rounded px-2 py-1 text-left text-xs hover:bg-background"
                              >
                                {itemText(t.inbox, c)}
                              </button>
                            </li>
                          ))}
                          {item.count > (item.children?.length ?? 0) && (
                            <li className="px-2 py-1 text-[11px] text-muted-foreground">{t.inbox.bell.andMore(item.count - (item.children?.length ?? 0))}</li>
                          )}
                        </ul>
                      )}
                    </li>
                  ))}
                </ul>
              )}
            </div>
            {others.length > 0 && (
              <div className="border-t border-border px-2 pb-0.5 pt-2">
                <p className="text-[11px] font-medium text-muted-foreground">{t.inbox.bell.others}</p>
                <ul className="mt-1 flex flex-col">
                  {others.map((o) => (
                    <li key={o.slug}>
                      <button
                        type="button"
                        onClick={() => go(`/o/${encodeURIComponent(o.slug)}/hosts`)}
                        className="flex w-full items-center justify-between gap-2 rounded px-2 py-1 text-left text-xs hover:bg-background"
                      >
                        <span className="truncate">{o.name}</span>
                        <span className="shrink-0 text-muted-foreground">{t.inbox.bell.othersCount(o.count)}</span>
                      </button>
                    </li>
                  ))}
                </ul>
              </div>
            )}
          </div>
        </Popover>
      )}
    </>
  );
}
