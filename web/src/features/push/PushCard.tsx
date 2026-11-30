import { useEffect, useState } from 'react';
import { SettingsCard } from '../../ui/settings.tsx';
import { Button } from '../../ui/button.tsx';
import { Pill } from '../../ui/badge.tsx';
import { useToast } from '../../ui/toastContext.ts';
import {
  useConfirmPushBrowser,
  usePushStatus,
  useRegisterPushBrowser,
  useRemovePushBrowser,
  useTestPush,
  type PushBrowser,
} from '../../api/hooks/usePush.ts';
import { ApiError } from '../../api/client.ts';
import { useFormat } from '../../i18n/format.ts';
import { useT } from '../../i18n/useT.ts';
import * as browser from './pushBrowser.ts';

/**
 * PushCard is browser push on the person's Notifications page (backlog
 * 4.44c): turning it on for this browser (the browser asks for its
 * permission), the person's browsers with when each was added and last
 * reached, removing one, and a test notification. It says plainly when
 * push cannot work: not over HTTPS, an iPhone or iPad outside the home
 * screen, a browser without push, notifications blocked, or a server
 * that cannot reach the push services. While push is off for the
 * installation the card is not shown.
 */
/** isRateLimited reports a 429 from the API (fix round 1, F2). */
function isRateLimited(e: unknown): boolean {
  return e instanceof ApiError && e.status === 429;
}

export function PushCard() {
  const t = useT();
  const p = t.push;
  const fmt = useFormat();
  const toast = useToast();
  const status = usePushStatus();
  const register = useRegisterPushBrowser();
  const confirm = useConfirmPushBrowser();
  const remove = useRemovePushBrowser();
  const test = useTestPush();
  const [local, setLocal] = useState<string | null | undefined>(undefined);
  const [problem, setProblem] = useState<string | null>(null);
  const why = browser.unsupported();
  const enabled = status.data?.enabled === true;
  const confirmBrowser = confirm.mutate;

  // Which subscription this browser holds; with its keys the server binds
  // it to this session (R6, fix round 1, F5), so "this browser" is right
  // after a new sign-in.
  useEffect(() => {
    if (!enabled || why) return;
    let gone = false;
    browser
      .current()
      .then((sub) => {
        if (gone) return;
        setLocal(sub?.endpoint ?? null);
        if (sub) confirmBrowser(sub);
      })
      .catch(() => !gone && setLocal(null));
    return () => {
      gone = true;
    };
  }, [enabled, why, confirmBrowser]);

  if (!status.data || !enabled) return null;
  const list = status.data.browsers ?? [];
  const onHere = !!local && list.some((b) => b.this_session);
  const denied = browser.permission() === 'denied';

  async function turnOn() {
    setProblem(null);
    const key = status.data?.public_key ?? '';
    try {
      let sub = await browser.subscribe(key);
      if (!sub) {
        setProblem(browser.permission() === 'denied' ? p.denied : p.dismissed);
        return;
      }
      try {
        await register.mutateAsync(sub);
      } catch (e) {
        // 409: the server holds this endpoint with other keys (someone
        // took it, or it is stale). A fresh subscription has a new
        // endpoint and keys, so the person heals it here (fix round 2).
        if (!(e instanceof ApiError && e.status === 409)) throw e;
        await browser.forget();
        sub = await browser.subscribe(key);
        if (!sub) {
          setProblem(p.failed);
          return;
        }
        await register.mutateAsync(sub);
      }
      setLocal(sub.endpoint);
    } catch (e) {
      setProblem(isRateLimited(e) ? p.tooOften : p.failed);
    }
  }

  function name(b: PushBrowser): string {
    return p.name(b.browser || p.unknownBrowser, b.system);
  }

  function drop(b: PushBrowser) {
    remove.mutate(b.id, {
      onSuccess: () => {
        if (b.this_session) {
          void browser.forget();
          setLocal(null);
        }
      },
      onError: () => toast.show(p.removeFailed, 'destructive'),
    });
  }

  function sendTest() {
    test.mutate(undefined, {
      onSuccess: (r) => {
        if (r.delivered > 0) toast.show(p.testSent(r.delivered));
        if (r.removed > 0) toast.show(p.testRemoved(r.removed));
        if (r.failed > 0) toast.show(p.testFailed, 'destructive');
      },
      onError: (e) => toast.show(isRateLimited(e) ? p.tooOften : p.testFailed, 'destructive'),
    });
  }

  return (
    <SettingsCard
      title={p.title}
      description={p.description}
      footer={
        <div className="flex flex-wrap items-center gap-3">
          {onHere ? (
            <span className="text-[13px] text-muted-foreground">{p.onHere}</span>
          ) : (
            <Button variant="primary" disabled={!!why || register.isPending} onClick={() => void turnOn()}>
              {p.turnOn}
            </Button>
          )}
          <Button disabled={list.length === 0 || test.isPending} onClick={sendTest}>
            {p.test}
          </Button>
        </div>
      }
    >
      <div className="flex flex-col gap-2 border-t border-border px-5 py-3 text-[13px]">
        {status.data.unreachable && (
          <p role="alert" className="rounded-md border border-destructive/40 px-3 py-2 text-destructive">
            {p.unreachable}
          </p>
        )}
        {why && (
          <p role="note" className="rounded-md border border-border px-3 py-2 text-muted-foreground">
            {p.unsupported[why]}
          </p>
        )}
        {!why && denied && !onHere && (
          <p role="note" className="rounded-md border border-border px-3 py-2 text-muted-foreground">
            {p.denied}
          </p>
        )}
        {problem && (
          <p role="alert" className="text-destructive">
            {problem}
          </p>
        )}
        <p className="text-[12.5px] text-muted-foreground">{p.limits}</p>
      </div>
      {list.length === 0 ? (
        <p className="border-t border-border px-5 py-4 text-[13px] text-muted-foreground">{p.none}</p>
      ) : (
        <ul aria-label={p.browsers} className="divide-y divide-border border-t border-border">
          {list.map((b) => (
            <li key={b.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-5 py-3 text-[13px]">
              <span className="min-w-0 flex-1">
                <span className="font-medium">{name(b)}</span>
                {b.this_session && (
                  <span className="ml-2">
                    <Pill tone="accent">{p.thisBrowser}</Pill>
                  </span>
                )}
                <span className="block text-[12px] text-muted-foreground">
                  {p.added(fmt.dateTime(b.created_at, { dateStyle: 'medium' }))} ·{' '}
                  {b.last_delivered_at ? p.lastDelivered(fmt.dateTime(b.last_delivered_at, { dateStyle: 'short', timeStyle: 'short' })) : p.nothingYet}
                </span>
              </span>
              <Button variant="ghost" aria-label={p.removeLabel(name(b))} disabled={remove.isPending} onClick={() => drop(b)}>
                {p.remove}
              </Button>
            </li>
          ))}
        </ul>
      )}
    </SettingsCard>
  );
}
