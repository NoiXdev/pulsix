import { useState, type FormEvent } from 'react';
import { Copy, RefreshCw, Trash2 } from 'lucide-react';
import { Button } from '../../ui/button.tsx';
import { Field } from '../../ui/field.tsx';
import { Input } from '../../ui/input.tsx';
import { Pill, type Tone } from '../../ui/badge.tsx';
import { useConfirm } from '../../ui/confirmContext.ts';
import { useToast } from '../../ui/toastContext.ts';
import { useCopy } from '../../ui/useCopy.ts';
import { useStatusDomain, useStatusDomainWrites } from '../../api/hooks/useStatusPages.ts';
import type { StatusDomain } from '../../api/types.ts';
import { useFormat } from '../../i18n/format.ts';
import { useT } from '../../i18n/useT.ts';

const STATE_TONE: Record<StatusDomain['state'], Tone> = {
  pending: 'unknown',
  verified: 'ok',
  failing: 'warn',
  unverified: 'crit',
};

/**
 * DomainCard is a page's custom domain (plan 5C-2 R15): the domain, its
 * verification state and last check, "Verify now", and the three steps
 * that make it work: the TXT record proving it, the record pointing it at
 * the installation, and the certificate.
 */
export function DomainCard({ org, pageId, canWrite }: { org: string; pageId: string; canWrite: boolean }) {
  const t = useT();
  const d = t.statusPages.domain;
  const query = useStatusDomain(org, pageId);
  const writes = useStatusDomainWrites(org, pageId);
  const toast = useToast();
  const confirm = useConfirm();
  const [draft, setDraft] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  if (query.isError) return <p className="text-xs text-[var(--px-crit)]">{d.loadFailed}</p>;
  if (!query.data) return null;
  const claim = query.data.domain;
  const value = draft ?? claim?.domain ?? '';
  const busy = writes.set.isPending || writes.remove.isPending || writes.verify.isPending;

  async function save(ev: FormEvent) {
    ev.preventDefault();
    setError(null);
    const next = value.trim();
    if (claim && next.toLowerCase().replace(/\.$/, '') !== claim.domain) {
      if (!(await confirm({ message: d.changeConfirm(claim.domain, next), confirmLabel: d.change }))) return;
    }
    try {
      await writes.set.mutateAsync(next);
      setDraft(null);
      toast.show(d.saved);
    } catch (err) {
      setError(err instanceof Error ? err.message : d.saveFailed);
    }
  }

  async function remove() {
    if (!claim) return;
    setError(null);
    if (!(await confirm({ message: d.removeConfirm(claim.domain), confirmLabel: d.remove, destructive: true }))) return;
    try {
      await writes.remove.mutateAsync();
      setDraft(null);
      toast.show(d.removed);
    } catch (err) {
      setError(err instanceof Error ? err.message : d.saveFailed);
    }
  }

  async function verify() {
    setError(null);
    try {
      await writes.verify.mutateAsync();
    } catch (err) {
      setError(err instanceof Error ? err.message : d.verifyFailed);
    }
  }

  return (
    <div className="flex max-w-2xl flex-col gap-4 rounded-lg border border-border bg-card p-4">
      <p className="text-xs text-muted-foreground">{d.help}</p>
      {claim ? <ClaimStatus claim={claim} /> : <p className="text-xs text-muted-foreground">{d.none}</p>}

      {canWrite && (
        <form className="flex flex-col gap-2" onSubmit={(ev) => void save(ev)}>
          <Field id="status-domain" label={d.field} hint={d.fieldHelp}>
            <Input id="status-domain" className="font-mono" value={value} maxLength={253} placeholder="status.example.com" disabled={busy} onChange={(ev) => setDraft(ev.target.value)} />
          </Field>
          <div className="flex flex-wrap justify-end gap-2">
            {claim && (
              <>
                <Button type="button" variant="ghost" disabled={busy} onClick={() => void remove()}>
                  <Trash2 size={13} /> {d.remove}
                </Button>
                <Button type="button" variant="ghost" disabled={busy} onClick={() => void verify()}>
                  <RefreshCw size={13} /> {writes.verify.isPending ? d.verifying : d.verify}
                </Button>
              </>
            )}
            <Button type="submit" variant="primary" disabled={busy || !value.trim() || value.trim() === claim?.domain}>
              {claim ? d.change : d.save}
            </Button>
          </div>
        </form>
      )}
      {error && (
        <p role="alert" className="text-xs text-[var(--px-crit)]">
          {error}
        </p>
      )}

      {claim && <Steps claim={claim} target={query.data.target} />}
    </div>
  );
}

function ClaimStatus({ claim }: { claim: StatusDomain }) {
  const t = useT();
  const d = t.statusPages.domain;
  const fmt = useFormat();
  return (
    <div className="flex flex-col gap-1 text-xs">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-mono font-medium">{claim.domain}</span>
        <Pill tone={STATE_TONE[claim.state]}>{d.state[claim.state]}</Pill>
      </div>
      <p className="text-muted-foreground">{d.stateHelp[claim.state]}</p>
      <p className="text-muted-foreground">
        {claim.checked_at && claim.last_result ? d.lastCheck(fmt.dateTime(claim.checked_at), d.result[claim.last_result]) : d.neverChecked}
      </p>
    </div>
  );
}

function Steps({ claim, target }: { claim: StatusDomain; target: string }) {
  const t = useT();
  const d = t.statusPages.domain;
  return (
    <div className="flex flex-col gap-3 border-t border-border pt-3 text-xs">
      <div className="flex flex-col gap-1">
        <span className="font-medium">{d.stepProof}</span>
        <span className="text-muted-foreground">{d.stepProofHelp}</span>
        <CopyRow label={d.name} value={claim.txt_name} />
        <CopyRow label={d.value} value={claim.txt_value} />
      </div>
      <div className="flex flex-col gap-1">
        <span className="font-medium">{d.stepPoint}</span>
        <span className="text-muted-foreground">{target ? d.stepPointHelp(target) : d.stepPointNoTarget}</span>
      </div>
      <div className="flex flex-col gap-1">
        <span className="font-medium">{d.stepTls}</span>
        <span className="text-muted-foreground">{d.stepTlsHelp}</span>
      </div>
    </div>
  );
}

function CopyRow({ label, value }: { label: string; value: string }) {
  const t = useT();
  const d = t.statusPages.domain;
  const copy = useCopy();
  return (
    <div className="flex items-center gap-2">
      <span className="w-12 shrink-0 text-muted-foreground">{label}</span>
      <code className="min-w-0 flex-1 truncate rounded border border-border bg-background px-2 py-1">{value}</code>
      <Button type="button" variant="ghost" aria-label={`${d.copy} ${label}`} onClick={() => void copy(value, d.copied)}>
        <Copy size={13} />
      </Button>
    </div>
  );
}
