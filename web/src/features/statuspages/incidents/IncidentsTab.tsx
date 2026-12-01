import { useState } from 'react';
import { Link, useNavigate } from '@tanstack/react-router';
import { Plus } from 'lucide-react';
import { Button } from '../../../ui/button.tsx';
import { Pill } from '../../../ui/badge.tsx';
import { Select } from '../../../ui/Select.tsx';
import { QueryLoading } from '../../../ui/QueryState.tsx';
import { useQueryGuard } from '../../../ui/useQueryGuard.tsx';
import { useIncidents, type IncidentFilter } from '../../../api/hooks/useIncidents.ts';
import { useStatusPages } from '../../../api/hooks/useStatusPages.ts';
import { useFormat } from '../../../i18n/format.ts';
import { useT } from '../../../i18n/useT.ts';
import { impactTone, STATUSES, statusTone } from './incidentsLogic.ts';
import { IncidentDialog } from './IncidentDialog.tsx';

/**
 * IncidentsTab is the Status pages area's Incidents tab (plan 5B R18):
 * open incidents first, then resolved, newest first, filtered by page and
 * status; each with its impact, status and the pages it is on (flagged
 * when its pages were all deleted). Operators open new ones here.
 */
export function IncidentsTab({ org, canWrite }: { org: string; canWrite: boolean }) {
  const t = useT();
  const s = t.incidents;
  const fmt = useFormat();
  const navigate = useNavigate();
  const [filter, setFilter] = useState<IncidentFilter>({});
  const [creating, setCreating] = useState(false);
  const list = useIncidents(org, filter);
  const pages = useStatusPages(org);
  const guard = useQueryGuard(list);
  const incidents = list.data?.incidents ?? [];

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <p className="max-w-2xl text-[13px] text-muted-foreground">{s.description}</p>
        {canWrite && (
          <Button variant="primary" onClick={() => setCreating(true)}>
            <Plus size={14} /> {s.newIncident}
          </Button>
        )}
      </div>
      <div className="flex flex-wrap gap-3">
        <div className="w-56">
          <Select
            aria-label={s.filterPage}
            placeholder={s.allPages}
            value={filter.pageId ?? ''}
            onChange={(v) => setFilter((f) => ({ ...f, pageId: v || undefined }))}
            options={[{ value: '', label: s.allPages }, ...(pages.data?.pages ?? []).map((p) => ({ value: p.id, label: p.name }))]}
          />
        </div>
        <div className="w-48">
          <Select
            aria-label={s.filterStatus}
            placeholder={s.allStatuses}
            value={filter.status ?? ''}
            onChange={(v) => setFilter((f) => ({ ...f, status: (v || undefined) as IncidentFilter['status'] }))}
            options={[
              { value: '', label: s.allStatuses },
              { value: 'open', label: s.open },
              ...STATUSES.map((st) => ({ value: st, label: s.statuses[st] })),
            ]}
          />
        </div>
      </div>
      {guard ??
        (!list.data ? (
          <QueryLoading />
        ) : incidents.length === 0 ? (
          <p className="text-sm text-muted-foreground">{s.empty}</p>
        ) : (
          <ul className="flex flex-col divide-y divide-border rounded-lg border border-border bg-card">
            {incidents.map((inc) => {
              const onPages = inc.pages?.length ?? 0;
              return (
                <li key={inc.id} className="flex flex-wrap items-center gap-x-4 gap-y-1 px-4 py-3 text-sm">
                  <Link to="/o/$org/status-pages/incidents/$id" params={{ org, id: inc.id }} className="font-medium hover:underline">
                    {inc.title}
                  </Link>
                  <Pill tone={impactTone(inc.impact)}>{s.impacts[inc.impact]}</Pill>
                  <Pill tone={statusTone(inc.status)}>{s.statuses[inc.status]}</Pill>
                  {onPages === 0 ? (
                    <span className="text-xs text-[var(--px-warn)]" title={s.onNoPageHint}>
                      {s.onNoPage}
                    </span>
                  ) : (
                    <span className="text-xs text-muted-foreground">{s.pageCount(onPages)}</span>
                  )}
                  <span className="ml-auto text-xs text-muted-foreground">{fmt.dateTime(inc.created_at)}</span>
                </li>
              );
            })}
          </ul>
        ))}
      {creating && (
        <IncidentDialog
          org={org}
          onClose={() => setCreating(false)}
          onSaved={(inc) => void navigate({ to: '/o/$org/status-pages/incidents/$id', params: { org, id: inc.id } })}
        />
      )}
    </div>
  );
}
