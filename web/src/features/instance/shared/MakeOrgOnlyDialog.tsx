import { useState } from 'react';
import { Dialog } from '../../../ui/dialog.tsx';
import { Button } from '../../../ui/button.tsx';
import { Field } from '../../../ui/field.tsx';
import { Select } from '../../../ui/Select.tsx';
import { QueryLoading } from '../../../ui/QueryState.tsx';
import { useUnsharePreview, useUnshareRepo } from '../../../api/hooks/useSharedRepoDefinitions.ts';
import type { RepoDefinition, UnshareOrg } from '../../../api/types.ts';
import { useT } from '../../../i18n/useT.ts';
import { useToast } from '../../../ui/toastContext.ts';
import { OrgList } from '../../repos/MakeSharedDialog.tsx';

export interface MakeOrgOnlyDialogProps {
  definition: RepoDefinition;
  onClose: () => void;
}

/**
 * MakeOrgOnlyDialog is "Make organization-only…" on a shared repository
 * (backlog 2.149): the admin picks the organization that keeps it — the
 * one it was made shared from, preselected when known — and the dialog
 * lists what happens. Any other organization that still uses its copy
 * (templates, schedules, runs, triggers, a playbook) blocks the change, as
 * does a job template definition on it; organizations that only set a
 * credential for it are listed for information.
 */
export function MakeOrgOnlyDialog({ definition, onClose }: MakeOrgOnlyDialogProps) {
  const t = useT();
  const s = t.instance.shared.repos.unshare;
  const toast = useToast();
  const preview = useUnsharePreview(definition.id);
  const unshare = useUnshareRepo(definition.id);
  const [chosen, setChosen] = useState<string | null>(null);
  const [failure, setFailure] = useState<string | null>(null);
  const p = preview.data?.preview;
  const orgs = p?.organizations ?? [];
  const templates = p?.templates ?? [];
  const target = chosen ?? p?.definition.origin_org_id ?? '';
  const targetOrg = orgs.find((o) => o.org.id === target);
  const others = orgs.filter((o) => o.org.id !== target);
  const blockers = targetOrg ? others.filter((o) => (o.uses ?? []).length > 0) : [];
  const configured = targetOrg ? others.filter((o) => o.configured && (o.uses ?? []).length === 0) : [];
  const uses = (o: UnshareOrg) => (o.uses ?? []).map((u) => s.uses[u]).join(', ');

  async function onConfirm() {
    if (!targetOrg) return;
    setFailure(null);
    try {
      await unshare.mutateAsync(targetOrg.org.id);
      toast.show(s.done(definition.name, targetOrg.org.name));
      onClose();
    } catch (err) {
      setFailure(err instanceof Error ? err.message : s.failed);
    }
  }

  return (
    <Dialog open onClose={onClose} title={s.title(definition.name)} dismissible={!unshare.isPending}>
      <div className="flex flex-col gap-3 text-[13px]">
        {preview.isPending && <QueryLoading />}
        {preview.isError && (
          <p role="alert" className="text-xs text-destructive">
            {preview.error instanceof Error ? preview.error.message : s.failed}
          </p>
        )}
        {p && (
          <>
            <p>{s.intro}</p>
            <Field id="unshare-target" label={s.target}>
              <Select
                id="unshare-target"
                placeholder={s.targetPlaceholder}
                value={target}
                onChange={(v) => setChosen(v)}
                options={orgs.map((o) => ({ value: o.org.id, label: o.org.name, hint: o.origin ? s.origin : o.org.slug }))}
              />
            </Field>
            {templates.length > 0 && (
              <div role="alert" className="flex flex-col gap-1 rounded-md border border-destructive/40 px-3 py-2 text-xs text-destructive">
                <span>{s.templates}</span>
                <ul className="list-disc pl-5">
                  {templates.map((name) => (
                    <li key={name}>{name}</li>
                  ))}
                </ul>
              </div>
            )}
            {targetOrg && <p className="text-muted-foreground">{s.removed(others.length)}</p>}
            {blockers.length > 0 && (
              <div role="alert" className="flex flex-col gap-1 rounded-md border border-destructive/40 px-3 py-2 text-xs text-destructive">
                <span>{s.usedBy}</span>
                <ul className="list-disc pl-5">
                  {blockers.map((o) => (
                    <li key={o.org.id}>
                      {o.org.name} ({uses(o)})
                    </li>
                  ))}
                </ul>
              </div>
            )}
            {configured.length > 0 && (
              <div className="flex flex-col gap-1 rounded-md border border-border px-3 py-2 text-xs">
                <span>{s.configured}</span>
                <OrgList orgs={configured.map((o) => o.org)} />
              </div>
            )}
          </>
        )}
        {failure && (
          <p role="alert" className="text-xs text-destructive">
            {failure}
          </p>
        )}
        <div className="flex justify-end gap-2 border-t border-border pt-3">
          <Button type="button" onClick={onClose}>
            {t.common.cancel}
          </Button>
          <Button
            type="button"
            variant="destructive"
            disabled={!targetOrg || blockers.length > 0 || templates.length > 0 || unshare.isPending}
            onClick={() => void onConfirm()}
          >
            {s.confirm}
          </Button>
        </div>
      </div>
    </Dialog>
  );
}
