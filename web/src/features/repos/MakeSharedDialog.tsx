import { useState } from 'react';
import { Dialog } from '../../ui/dialog.tsx';
import { Button } from '../../ui/button.tsx';
import { QueryLoading } from '../../ui/QueryState.tsx';
import { useSharePreview, useShareRepo } from '../../api/hooks/useSharedRepoDefinitions.ts';
import type { OrgRef } from '../../api/types.ts';
import { useT } from '../../i18n/useT.ts';
import { useToast } from '../../ui/toastContext.ts';

export interface MakeSharedDialogProps {
  /** The organization's slug (its repository list refreshes) and id. */
  org: string;
  orgId: string;
  repo: { id: string; name: string };
  onClose: () => void;
}

export function OrgList({ orgs }: { orgs: readonly OrgRef[] }) {
  return (
    <ul className="list-disc pl-5">
      {orgs.map((o) => (
        <li key={o.id}>
          {o.name} <span className="text-muted-foreground">({o.slug})</span>
        </li>
      ))}
    </ul>
  );
}

/**
 * MakeSharedDialog is an instance admin's "Make shared…" on an
 * organization's own repository (backlog 2.149): it loads what the change
 * would do, lists it, and confirms. Another organization with its own
 * repository of the same name blocks it (the confirm stays disabled); one
 * with its own repository at the same address is only listed — it keeps
 * that repository.
 */
export function MakeSharedDialog({ org, orgId, repo, onClose }: MakeSharedDialogProps) {
  const t = useT();
  const s = t.repos.share;
  const toast = useToast();
  const preview = useSharePreview(orgId, repo.id);
  const share = useShareRepo(org);
  const [failure, setFailure] = useState<string | null>(null);
  const p = preview.data?.preview;
  const nameTaken = p?.name_taken_by ?? [];
  const sameURL = p?.same_url ?? [];

  async function onConfirm() {
    setFailure(null);
    try {
      await share.mutateAsync({ org_id: orgId, repo_id: repo.id });
      toast.show(s.done(repo.name));
      onClose();
    } catch (err) {
      setFailure(err instanceof Error ? err.message : s.failed);
    }
  }

  return (
    <Dialog open onClose={onClose} title={s.title(repo.name)} dismissible={!share.isPending}>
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
            <ul className="list-disc pl-5 text-muted-foreground">
              <li>{s.visible}</li>
              <li>{s.keeps}</li>
              <li>{s.others(p.projections)}</li>
              <li>{s.noDelete}</li>
            </ul>
            {nameTaken.length > 0 && (
              <div role="alert" className="flex flex-col gap-1 rounded-md border border-destructive/40 px-3 py-2 text-xs text-destructive">
                <span>{s.nameTaken(p.name)}</span>
                <OrgList orgs={nameTaken} />
              </div>
            )}
            {sameURL.length > 0 && (
              <div className="flex flex-col gap-1 rounded-md border border-border px-3 py-2 text-xs">
                <span>{s.sameUrl}</span>
                <OrgList orgs={sameURL} />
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
          <Button type="button" variant="primary" disabled={!p || nameTaken.length > 0 || share.isPending} onClick={() => void onConfirm()}>
            {s.confirm}
          </Button>
        </div>
      </div>
    </Dialog>
  );
}
