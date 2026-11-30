import { useState, type FormEvent } from 'react';
import { Copy } from 'lucide-react';
import { Dialog } from '../../ui/dialog.tsx';
import { Button } from '../../ui/button.tsx';
import { Input } from '../../ui/input.tsx';
import { Label } from '../../ui/label.tsx';
import { Select } from '../../ui/Select.tsx';
import { Switch } from '../../ui/switch.tsx';
import { useCopy } from '../../ui/useCopy.ts';
import { useZones } from '../../api/hooks/useHosts.ts';
import { useCreateRolloutLink } from '../../api/hooks/useRollout.ts';
import { useT } from '../../i18n/useT.ts';
import { expiryFrom, parseTags } from './rolloutTags.ts';

/** RolloutLinkDialog creates a rollout link (backlog 3.137b) and then shows
 * its URL to hand out. Approval is on and probing off by default. */
export function RolloutLinkDialog({ org, orgName, onClose }: { org: string; orgName: string; onClose: () => void }) {
  const t = useT();
  const m = t.rollout.dialog;
  const copy = useCopy();
  const zones = useZones(org);
  const create = useCreateRolloutLink(org);
  const [name, setName] = useState('');
  const [displayName, setDisplayName] = useState(orgName);
  const [zoneId, setZoneId] = useState('');
  const [tags, setTags] = useState('');
  const [maxDevices, setMaxDevices] = useState(50);
  const [days, setDays] = useState(30);
  const [needsApproval, setNeedsApproval] = useState(true);
  const [allowProbing, setAllowProbing] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [createdURL, setCreatedURL] = useState<string | null>(null);
  const zoneList = zones.data?.zones ?? [];
  const zone = zoneId || zoneList[0]?.id || '';

  async function submit(e: FormEvent) {
    e.preventDefault();
    setError(null);
    const parsed = parseTags(tags);
    if (parsed === null) {
      setError(m.tagsInvalid);
      return;
    }
    try {
      const res = await create.mutateAsync({
        name: name.trim(),
        display_name: displayName.trim(),
        zone_id: zone,
        needs_approval: needsApproval,
        allow_probing: allowProbing,
        max_devices: maxDevices,
        expires_at: expiryFrom(new Date(), days),
        ...(parsed ? { tags: parsed } : {}),
      });
      setCreatedURL(res.link.url);
    } catch (err) {
      setError(err instanceof Error ? err.message : m.createFailed);
    }
  }

  if (createdURL) {
    return (
      <Dialog open onClose={onClose} title={m.createdTitle}>
        <div className="flex flex-col gap-3">
          <p className="text-xs text-muted-foreground">{m.createdText}</p>
          <div className="flex items-center gap-2">
            <code className="flex-1 truncate rounded-md border border-border bg-background px-2 py-1.5 font-mono text-xs" aria-label={t.rollout.links.title}>
              {createdURL}
            </code>
            <Button type="button" variant="ghost" aria-label={t.rollout.links.copy} onClick={() => void copy(createdURL, t.rollout.links.copied)}>
              <Copy size={13} />
            </Button>
          </div>
          <div className="flex justify-end">
            <Button type="button" variant="primary" onClick={onClose}>
              {m.done}
            </Button>
          </div>
        </div>
      </Dialog>
    );
  }

  return (
    <Dialog open onClose={onClose} title={m.title}>
      <form className="flex flex-col gap-3" onSubmit={(e) => void submit(e)}>
        <Label htmlFor="rollout-name">{m.name}</Label>
        <Input id="rollout-name" value={name} maxLength={64} required onChange={(e) => setName(e.target.value)} />
        <p className="-mt-2 text-xs text-muted-foreground">{m.nameHelp}</p>
        <Label htmlFor="rollout-display">{m.displayName}</Label>
        <Input id="rollout-display" value={displayName} maxLength={100} required onChange={(e) => setDisplayName(e.target.value)} />
        <p className="-mt-2 text-xs text-muted-foreground">{m.displayNameHelp}</p>
        <Label htmlFor="rollout-zone">{m.zone}</Label>
        <Select id="rollout-zone" options={zoneList.map((z) => ({ value: z.id, label: `${z.name} (${z.slug})` }))} value={zone} onChange={setZoneId} />
        <Label htmlFor="rollout-tags">{m.tags}</Label>
        <Input id="rollout-tags" className="font-mono" value={tags} placeholder={`rollout=${name || '…'}`} onChange={(e) => setTags(e.target.value)} />
        <p className="-mt-2 text-xs text-muted-foreground">{m.tagsHelp}</p>
        <div className="grid grid-cols-2 gap-3">
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="rollout-max">{m.maxDevices}</Label>
            <Input id="rollout-max" type="number" min={1} max={10000} value={maxDevices} onChange={(e) => setMaxDevices(Number(e.target.value))} />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="rollout-days">{m.validDays}</Label>
            <Input id="rollout-days" type="number" min={1} max={365} value={days} onChange={(e) => setDays(Number(e.target.value))} />
          </div>
        </div>
        <label className="flex items-start gap-2 text-xs">
          <Switch id="rollout-approval" checked={needsApproval} onCheckedChange={setNeedsApproval} aria-label={m.needsApproval} />
          <span>
            <span className="font-medium">{m.needsApproval}</span>
            <span className="block text-muted-foreground">{m.needsApprovalHelp}</span>
          </span>
        </label>
        <label className="flex items-start gap-2 text-xs">
          <Switch id="rollout-probing" checked={allowProbing} onCheckedChange={setAllowProbing} aria-label={m.allowProbing} />
          <span>
            <span className="font-medium">{m.allowProbing}</span>
            <span className="block text-muted-foreground">{m.allowProbingHelp}</span>
          </span>
        </label>
        {error && <p className="text-xs text-[var(--px-crit)]">{error}</p>}
        <div className="flex justify-end gap-2">
          <Button type="button" onClick={onClose}>
            {t.common.cancel}
          </Button>
          <Button type="submit" variant="primary" disabled={create.isPending || !zone || !name.trim() || !displayName.trim()}>
            {m.create}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}
