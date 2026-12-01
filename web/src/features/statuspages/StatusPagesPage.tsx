import { useState } from 'react';
import { Link, useParams } from '@tanstack/react-router';
import { Copy, Plus } from 'lucide-react';
import { Button } from '../../ui/button.tsx';
import { Pill } from '../../ui/badge.tsx';
import { QueryLoading } from '../../ui/QueryState.tsx';
import { useQueryGuard } from '../../ui/useQueryGuard.tsx';
import { useCopy } from '../../ui/useCopy.ts';
import { useOrg } from '../../api/hooks/useOrgs.ts';
import { useStatusPages } from '../../api/hooks/useStatusPages.ts';
import { may } from '../../lib/roles.ts';
import { useT } from '../../i18n/useT.ts';
import { CreateStatusPageDialog } from './CreateStatusPageDialog.tsx';

/**
 * StatusPagesPage lists the organization's status pages (plan 5A-1): name,
 * address (copyable), whether it is published and how many components it
 * has. Every member reads it; operators create pages here and edit them on
 * the page's own editor. When pages have no address on this installation
 * it says why.
 */
export function StatusPagesPage() {
  const t = useT();
  const s = t.statusPages;
  const { org } = useParams({ strict: false }) as { org: string };
  const orgInfo = useOrg(org);
  const role = orgInfo.data?.org.role;
  const canRead = may(role, 'statuspages.read');
  const canWrite = may(role, 'statuspages.write');
  const pages = useStatusPages(org, !!orgInfo.data && canRead);
  const copy = useCopy();
  const [creating, setCreating] = useState(false);
  const orgGuard = useQueryGuard(orgInfo);
  const guard = useQueryGuard(pages);
  if (orgGuard) return orgGuard;
  if (!orgInfo.data) return <QueryLoading />;
  if (!canRead) return <p className="text-sm text-muted-foreground">{s.noAccess}</p>;
  if (guard) return guard;
  if (!pages.data) return <QueryLoading />;
  const { address } = pages.data;
  const list = pages.data.pages ?? [];

  return (
    <div className="flex flex-col gap-6">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex max-w-2xl flex-col gap-1">
          <h1 className="text-xl font-semibold">{s.title}</h1>
          <p className="text-[13px] text-muted-foreground">{s.description}</p>
        </div>
        {canWrite && (
          <Button variant="primary" onClick={() => setCreating(true)}>
            <Plus size={14} /> {s.newPage}
          </Button>
        )}
      </div>
      {!address.available && address.reason && <p className="text-xs text-[var(--px-warn)]">{s.noAddress[address.reason]}</p>}
      {list.length === 0 ? (
        <p className="text-sm text-muted-foreground">{s.empty}</p>
      ) : (
        <ul className="flex flex-col divide-y divide-border rounded-lg border border-border bg-card">
          {list.map((p) => (
            <li key={p.id} className="flex flex-wrap items-center gap-x-4 gap-y-1 px-4 py-3 text-sm">
              <Link to="/o/$org/status-pages/$id" params={{ org, id: p.id }} className="font-medium hover:underline">
                {p.name}
              </Link>
              <Pill tone={p.published ? 'ok' : 'unknown'}>{p.published ? s.published : s.draft}</Pill>
              <span className="text-xs text-muted-foreground">{s.components(p.component_count)}</span>
              {p.url && (
                <span className="ml-auto inline-flex min-w-0 items-center gap-1">
                  <code className="truncate font-mono text-xs text-muted-foreground">{p.url}</code>
                  <Button type="button" variant="ghost" aria-label={`${s.copy}: ${p.name}`} onClick={() => void copy(p.url, s.copied)}>
                    <Copy size={13} />
                  </Button>
                </span>
              )}
            </li>
          ))}
        </ul>
      )}
      {creating && <CreateStatusPageDialog org={org} onClose={() => setCreating(false)} />}
    </div>
  );
}
