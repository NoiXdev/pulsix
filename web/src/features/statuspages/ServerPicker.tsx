import { useState } from 'react';
import { Label } from '../../ui/label.tsx';
import { Select } from '../../ui/Select.tsx';
import { useHosts } from '../../api/hooks/useHosts.ts';
import { useT } from '../../i18n/useT.ts';

const SEARCH = 'h-8 w-full rounded-md border border-border bg-background px-2 text-xs text-foreground disabled:opacity-50';

/**
 * ServerPicker chooses the server a component shows. Like the checks'
 * HostPicker it searches through the API rather than filtering one page,
 * and it lists servers only: a client device cannot be shown on a status
 * page (plan R8). The host already chosen stays an option whatever the
 * search answers.
 */
export function ServerPicker({ org, value, currentName, onChange }: { org: string; value: string; currentName?: string; onChange: (id: string) => void }) {
  const t = useT();
  const m = t.statusPages.dialog;
  const [q, setQ] = useState('');
  const hosts = useHosts(org, { q }, { keepPrevious: true });
  const servers = (hosts.data?.pages.flatMap((p) => p.hosts ?? []) ?? []).filter((h) => h.kind === 'server');
  const missing = value !== '' && !servers.some((h) => h.id === value);
  return (
    <div className="flex flex-col gap-1">
      <Label htmlFor="status-component-host">{m.host}</Label>
      <input type="search" aria-label={m.hostSearch} placeholder={m.hostSearch} className={SEARCH} value={q} onChange={(e) => setQ(e.target.value)} />
      <Select
        id="status-component-host"
        placeholder={m.host}
        required
        value={value}
        onChange={onChange}
        options={[...(missing ? [{ value, label: currentName ?? value }] : []), ...servers.map((h) => ({ value: h.id, label: h.name }))]}
      />
      {hosts.hasNextPage && <span className="text-[11px] text-muted-foreground">{t.checks.hostPicker.moreMatch}</span>}
    </div>
  );
}
