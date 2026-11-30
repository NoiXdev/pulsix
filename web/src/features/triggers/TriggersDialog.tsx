import { useState } from 'react';
import { Copy } from 'lucide-react';
import { Dialog } from '../../ui/dialog.tsx';
import { Button } from '../../ui/button.tsx';
import { useCopy } from '../../ui/useCopy.ts';
import { useToast } from '../../ui/toastContext.ts';
import type { Trigger, TriggerInput } from '../../api/types.ts';
import { type TriggerTarget, useCreateTrigger, useTestTrigger, useTriggers } from '../../api/hooks/useTriggers.ts';
import { Deliveries } from './Deliveries.tsx';
import { SecretBox } from './SecretBox.tsx';
import { TriggerForm } from './TriggerForm.tsx';
import { authLabel, presetLabel } from './presets.ts';
import { outcomeLabel } from './outcome.ts';
import { useT } from '../../i18n/useT.ts';
import { snippets } from './snippets.ts';
import { useTriggerCommands } from './useTriggerCommands.ts';
import { useFormat } from '../../i18n/format.ts';
import { PendingRun } from './PendingRun.tsx';
import { useSettleSummary } from './useSettleSummary.ts';
import { ReviewNotice } from '../../ui/review-notice.tsx';
import { reviewHref } from '../../ui/reviewHref.ts';
import { useConfirm } from '../../ui/confirmContext.ts';
import { TriggerNotifications } from './TriggerNotifications.tsx';

/** TriggersDialog is the mockup's Triggers card for one job template or
 * git repository: every incoming webhook with URL, sender, allowlist,
 * mapping, rate limit and its delivery log, plus create, edit, rotate,
 * test call and the sender setup snippets. A template-run trigger also
 * shows its notification rules (backlog 2.72), editable with canWrite and
 * canPickChannels (channels.read). */
export function TriggersDialog({ org, target, canWrite, canRun, canPickChannels = false, onClose }: {
  org: string;
  target: TriggerTarget;
  canWrite: boolean;
  canRun: boolean;
  canPickChannels?: boolean;
  onClose: () => void;
}) {
  const t = useT();
  const m = t.triggers;
  const triggers = useTriggers(org, target);
  const create = useCreateTrigger(org);
  const [creating, setCreating] = useState(false);
  const [secret, setSecret] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const list = triggers.data?.triggers ?? [];

  async function onCreate(body: TriggerInput) {
    setError(null);
    try {
      const res = await create.mutateAsync(body);
      setSecret(res.secret);
      setCreating(false);
    } catch (err) {
      setError(err instanceof Error ? err.message : m.createFailed);
    }
  }

  return (
    <Dialog open onClose={onClose} title={m.dialogTitle(target.name)} size="wide">
      <div className="flex flex-col gap-4">
        <p className="text-xs text-muted-foreground">
          {target.kind === 'template_run' ? m.hintRun : m.hintRepo}
        </p>
        {secret && <SecretBox secret={secret} onDone={() => setSecret(null)} />}
        {list.map((t) => (
          <TriggerCard key={t.id} org={org} target={target} trigger={t} canWrite={canWrite} canRun={canRun} canNotify={canWrite && canPickChannels} onSecret={setSecret} />
        ))}
        {list.length === 0 && !creating && <p className="text-xs text-muted-foreground">{m.none}</p>}
        {creating ? (
          <TriggerForm target={target} submitLabel={m.createTrigger} pending={create.isPending} error={error} onSubmit={(b) => void onCreate(b)} onCancel={() => setCreating(false)} />
        ) : (
          canWrite && (
            <Button type="button" variant="primary" onClick={() => setCreating(true)}>
              {m.newTrigger}
            </Button>
          )
        )}
      </div>
    </Dialog>
  );
}

function TriggerCard({ org, target, trigger: t, canWrite, canRun, canNotify, onSecret }: {
  org: string;
  target: TriggerTarget;
  trigger: Trigger;
  canWrite: boolean;
  canRun: boolean;
  canNotify: boolean;
  onSecret: (s: string) => void;
}) {
  const i18n = useT();
  const m = i18n.triggers;
  const toast = useToast();
  const ask = useConfirm();
  const copy = useCopy();
  const commands = useTriggerCommands(org, t);
  const test = useTestTrigger(org);
  const [editing, setEditing] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [tab, setTab] = useState<'curl' | 'github' | 'gitlab' | 'gitea'>('curl');
  const sn = snippets(t, i18n);
  const mapping = Object.entries(t.mapping.extra_vars ?? {});
  const settle = useSettleSummary(t);
  const settling = (t.settle_seconds ?? 0) > 0;
  const fmt = useFormat();

  async function onRotate() {
    const fresh = await commands.rotate();
    if (fresh) onSecret(fresh.secret);
  }

  async function onTest() {
    const message = settling ? m.testConfirmSettling(t.name) : m.testConfirm[t.kind === 'repo_sync' ? 'repo_sync' : 'template_run'](t.name);
    if (!(await ask({ message }))) return;
    try {
      const res = await test.mutateAsync({ id: t.id });
      toast.show(res.outcome === 'collected' && res.due_at ? m.testCollected(fmt.dateTime(res.due_at)) : m.testResult(outcomeLabel(res.outcome, i18n)));
    } catch (err) {
      toast.show(err instanceof Error ? err.message : m.testFailed, 'destructive');
    }
  }

  async function onSave(body: TriggerInput) {
    setError(null);
    const failed = await commands.save(body);
    if (failed) setError(failed);
    else setEditing(false);
  }

  if (editing) {
    return <TriggerForm target={target} initial={t} submitLabel={i18n.common.save} pending={commands.saving} error={error} onSubmit={(b) => void onSave(b)} onCancel={() => setEditing(false)} />;
  }

  return (
    <div className="flex flex-col gap-2 rounded-md border border-border p-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">{t.name}</span>
        <span className="text-xs text-muted-foreground">{t.enabled ? m.enabled : m.disabled}</span>
      </div>
      {t.disabled_reason && (
        <ReviewNotice title={m.pausedForReview} hint={m.pausedForReviewHint} linkLabel={m.openReview} href={reviewHref(org, t.review_request_id)} />
      )}
      <div className="flex items-center gap-2">
        <span className="text-xs font-semibold">POST</span>
        <code className="flex-1 truncate font-mono text-xs">{t.url}</code>
        <Button type="button" variant="ghost" aria-label={m.copyUrl} onClick={() => void copy(t.url)}>
          <Copy size={13} />
        </Button>
      </div>
      <p className="text-xs">
        {t.preset === 'custom'
          ? m.authCustom(presetLabel(t.preset, m.preset), authLabel(t.auth, m.authMode), t.signature_header, t.signature_prefix ?? '')
          : m.auth(presetLabel(t.preset, m.preset), t.signature_header)}
      </p>
      {t.timestamp_header && <p className="text-xs">{m.replay(t.timestamp_header)}</p>}
      <div className="flex flex-wrap gap-1 text-xs">
        <span>{m.allowedSources}</span>
        {(t.allow_cidrs ?? []).length === 0 ? (
          <span className="text-muted-foreground">{m.anySource}</span>
        ) : (
          (t.allow_cidrs ?? []).map((c) => (
            <span key={c} className="font-mono">
              {c}
            </span>
          ))
        )}
      </div>
      {(mapping.length > 0 || t.mapping.limit) && (
        <ul className="font-mono text-xs">
          {mapping.map(([name, path]) => (
            <li key={name}>{`${path} → ${name}`}</li>
          ))}
          {t.mapping.limit && <li>{`${t.mapping.limit} → limit`}</li>}
        </ul>
      )}
      <p className="text-xs">{m.rate(t.rate_limit.count, t.rate_limit.per, settling ? m.rateAction.wait : t.on_active === 'skip' ? m.rateAction.skip : m.rateAction.queue)}</p>
      <p className="text-xs">{`${m.settle.label}: ${settle}`}</p>
      <PendingRun org={org} trigger={t} canRun={canWrite && (canRun || t.kind === 'repo_sync')} canDiscard={canWrite} />
      {canWrite && (
        <div className="flex flex-wrap gap-2">
          <Button type="button" onClick={() => void onRotate()}>
            {m.rotate}
          </Button>
          {(canRun || t.kind === 'repo_sync') && (
            <Button
              type="button"
              title={m.testTitle[t.kind === 'repo_sync' ? 'repo_sync' : 'template_run']}
              onClick={() => void onTest()}
            >
              {m.testCall}
            </Button>
          )}
          <Button type="button" onClick={() => setEditing(true)}>
            {m.edit}
          </Button>
          <Button type="button" variant="destructive" disabled={commands.removing} onClick={() => void commands.remove()}>
            {i18n.common.delete}
          </Button>
        </div>
      )}
      {t.kind === 'template_run' && <TriggerNotifications org={org} triggerId={t.id} canWrite={canNotify} />}
      <Deliveries org={org} id={t.id} />
      <details className="text-xs">
        <summary className="cursor-pointer">{m.senderSetup}</summary>
        <div role="tablist" className="mt-2 flex gap-3">
          {(['curl', 'github', 'gitlab', 'gitea'] as const).map((k) => (
            <button key={k} type="button" role="tab" aria-selected={tab === k} className={tab === k ? 'font-semibold text-primary' : 'text-muted-foreground'} onClick={() => setTab(k)}>
              {k}
            </button>
          ))}
        </div>
        <pre className="mt-2 overflow-x-auto rounded-md border border-border bg-background p-2 font-mono text-[11px]">{sn[tab]}</pre>
      </details>
    </div>
  );
}
