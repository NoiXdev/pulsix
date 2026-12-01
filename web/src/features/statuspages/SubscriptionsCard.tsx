import { useState, type FormEvent } from 'react';
import { Trash2 } from 'lucide-react';
import { Button } from '../../ui/button.tsx';
import { Field } from '../../ui/field.tsx';
import { Input } from '../../ui/input.tsx';
import { Pill } from '../../ui/badge.tsx';
import { Switch } from '../../ui/switch.tsx';
import { useConfirm } from '../../ui/confirmContext.ts';
import { useToast } from '../../ui/toastContext.ts';
import { useStatusSubscribers, useStatusSubscriptions, useStatusSubscriptionWrites } from '../../api/hooks/useStatusPages.ts';
import type { StatusSubscriber } from '../../api/types.ts';
import { useFormat } from '../../i18n/format.ts';
import { useT } from '../../i18n/useT.ts';

/** The most subscribers the API lists (plan 5C-3 R14). */
const MAX_LISTED = 1000;

/**
 * SubscriptionsCard is a page's visitor e-mail subscriptions (plan 5C-3
 * R9, R14): the switch, disabled with the reason while the installation
 * cannot send the mails, the privacy link, the counts and, for operators
 * and above, the subscribers with "Remove". Addresses are personal data
 * and appear nowhere else in the interface.
 */
export function SubscriptionsCard({ org, pageId, canWrite }: { org: string; pageId: string; canWrite: boolean }) {
  const t = useT();
  const s = t.statusPages.subscriptions;
  const query = useStatusSubscriptions(org, pageId);
  const writes = useStatusSubscriptionWrites(org, pageId);
  const toast = useToast();
  const [enabled, setEnabled] = useState<boolean | null>(null);
  const [privacy, setPrivacy] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  if (query.isError) return <p className="text-xs text-[var(--px-crit)]">{s.loadFailed}</p>;
  if (!query.data) return null;
  const saved = query.data;
  const on = enabled ?? saved.enabled;
  const link = privacy ?? saved.privacy_url;
  // Turning it on needs the installation to send mail; keeping it on or
  // turning it off does not (plan 5C-3 R9).
  const blocked = !saved.available && !saved.enabled;
  const dirty = on !== saved.enabled || link.trim() !== saved.privacy_url;
  const busy = writes.set.isPending;

  async function save(ev: FormEvent) {
    ev.preventDefault();
    setError(null);
    try {
      await writes.set.mutateAsync({ enabled: on, privacy_url: link.trim() });
      setEnabled(null);
      setPrivacy(null);
      toast.show(s.saved);
    } catch (err) {
      setError(err instanceof Error ? err.message : s.saveFailed);
    }
  }

  return (
    <div className="flex max-w-2xl flex-col gap-4 rounded-lg border border-border bg-card p-4">
      <p className="text-xs text-muted-foreground">{s.help}</p>
      <form className="flex flex-col gap-3" onSubmit={(ev) => void save(ev)}>
        <label className="flex items-start gap-2 text-xs">
          <Switch checked={on} disabled={!canWrite || busy || (blocked && !on)} onCheckedChange={setEnabled} aria-label={s.enabled} />
          <span>
            <span className="font-medium">{s.enabled}</span>
            {!saved.available && saved.unavailable_reason && (
              <span className="block text-muted-foreground">{s.unavailable[saved.unavailable_reason]}</span>
            )}
          </span>
        </label>
        <Field id="status-privacy" label={s.privacy} hint={s.privacyHelp}>
          <Input
            id="status-privacy"
            type="url"
            value={link}
            maxLength={500}
            placeholder="https://example.com/privacy"
            disabled={!canWrite || busy}
            onChange={(ev) => setPrivacy(ev.target.value)}
          />
        </Field>
        {canWrite && (
          <div className="flex justify-end">
            <Button type="submit" variant="primary" disabled={busy || !dirty}>
              {s.save}
            </Button>
          </div>
        )}
      </form>
      {error && (
        <p role="alert" className="text-xs text-[var(--px-crit)]">
          {error}
        </p>
      )}
      <div className="flex flex-col gap-1 border-t border-border pt-3 text-xs">
        <span className="font-medium">{s.counts(saved.confirmed, saved.pending)}</span>
        {saved.pending > 0 && <span className="text-muted-foreground">{s.pendingHelp}</span>}
      </div>
      {canWrite && <SubscriberList org={org} pageId={pageId} />}
    </div>
  );
}

function SubscriberList({ org, pageId }: { org: string; pageId: string }) {
  const t = useT();
  const s = t.statusPages.subscriptions;
  const fmt = useFormat();
  const query = useStatusSubscribers(org, pageId, true);
  const writes = useStatusSubscriptionWrites(org, pageId);
  const confirm = useConfirm();
  const toast = useToast();
  const [error, setError] = useState<string | null>(null);

  async function remove(sub: StatusSubscriber) {
    setError(null);
    if (!(await confirm({ message: s.removeConfirm(sub.email), confirmLabel: s.remove, destructive: true }))) return;
    try {
      await writes.remove.mutateAsync(sub.id);
      toast.show(s.removed);
    } catch (err) {
      setError(err instanceof Error ? err.message : s.removeFailed);
    }
  }

  const list = query.data?.subscribers ?? [];
  return (
    <div className="flex flex-col gap-2 border-t border-border pt-3 text-xs">
      <span className="font-medium">{s.listTitle}</span>
      <span className="text-muted-foreground">{s.listHelp}</span>
      {query.isError && <p className="text-[var(--px-crit)]">{s.loadFailed}</p>}
      {query.data && list.length === 0 && <p className="text-muted-foreground">{s.listEmpty}</p>}
      {list.length > 0 && (
        <ul className="flex flex-col divide-y divide-border rounded border border-border">
          {list.map((sub) => (
            <li key={sub.id} className="flex flex-wrap items-center gap-2 px-2 py-1.5">
              <span className="min-w-0 flex-1 truncate font-mono">{sub.email}</span>
              <Pill tone={sub.state === 'confirmed' ? 'ok' : 'unknown'}>{sub.state === 'confirmed' ? s.confirmed : s.pending}</Pill>
              <span className="text-muted-foreground">{s.since(fmt.dateTime(sub.confirmed_at ?? sub.created_at))}</span>
              <Button
                type="button"
                variant="ghost"
                aria-label={s.removeLabel(sub.email)}
                disabled={writes.remove.isPending}
                onClick={() => void remove(sub)}
              >
                <Trash2 size={13} />
              </Button>
            </li>
          ))}
        </ul>
      )}
      {list.length >= MAX_LISTED && <p className="text-muted-foreground">{s.listMore}</p>}
      {error && (
        <p role="alert" className="text-[var(--px-crit)]">
          {error}
        </p>
      )}
    </div>
  );
}
