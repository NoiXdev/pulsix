import { useState, type FormEvent } from 'react';
import { Dialog } from '../../ui/dialog.tsx';
import { Button } from '../../ui/button.tsx';
import { Field } from '../../ui/field.tsx';
import { Input } from '../../ui/input.tsx';
import { Select } from '../../ui/Select.tsx';
import { useHostChecks, useMonitoringGroups } from '../../api/hooks/useChecks.ts';
import { useStatusComponentWrites } from '../../api/hooks/useStatusPages.ts';
import type { StatusComponent, StatusComponentInput, StatusSection } from '../../api/types.ts';
import { useT } from '../../i18n/useT.ts';
import { ServerPicker } from './ServerPicker.tsx';

/** The target kinds, typed by the API (StatusTargetBody.kind). */
type Kind = StatusComponentInput['target']['kind'];
const KINDS: readonly Kind[] = ['host', 'group', 'check'];

/**
 * ComponentDialog adds a component to a page or edits one: the display
 * name visitors read, an optional description and section, and the target
 * — a server, a monitoring group, or one check on a server with an
 * optional item. The display name starts empty on purpose: the public page
 * must not show a host name unless somebody typed it.
 */
export function ComponentDialog({
  org, pageId, sections, component, onClose,
}: {
  org: string;
  pageId: string;
  sections: StatusSection[];
  component?: StatusComponent;
  onClose: () => void;
}) {
  const t = useT();
  const m = t.statusPages.dialog;
  const writes = useStatusComponentWrites(org, pageId);
  const [displayName, setDisplayName] = useState(component?.display_name ?? '');
  const [description, setDescription] = useState(component?.description ?? '');
  const [sectionId, setSectionId] = useState(component?.section_id ?? '');
  const [kind, setKind] = useState<Kind>(component?.target.kind ?? 'host');
  const [hostId, setHostId] = useState(component?.target.host_id ?? '');
  const [groupId, setGroupId] = useState(component?.target.group_id ?? '');
  const [checkKey, setCheckKey] = useState(component?.target.check_key ?? '');
  const [item, setItem] = useState(component?.target.item ?? '');
  const [error, setError] = useState<string | null>(null);
  const pending = writes.create.isPending || writes.update.isPending;
  const targetReady = kind === 'group' ? !!groupId : !!hostId && (kind === 'host' || !!checkKey);

  async function submit(e: FormEvent) {
    e.preventDefault();
    setError(null);
    const body: StatusComponentInput = {
      display_name: displayName.trim(),
      description: description.trim(),
      section_id: sectionId,
      target:
        kind === 'group'
          ? { kind, group_id: groupId }
          : kind === 'host'
            ? { kind, host_id: hostId }
            : { kind, host_id: hostId, check_key: checkKey, item },
    };
    try {
      if (component) await writes.update.mutateAsync({ componentId: component.id, body });
      else await writes.create.mutateAsync(body);
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : m.failed);
    }
  }

  return (
    <Dialog open onClose={onClose} title={component ? m.editTitle : m.addTitle}>
      <form className="flex flex-col gap-3" onSubmit={(e) => void submit(e)}>
        <Field id="status-component-name" label={m.displayName} hint={m.displayNameHelp}>
          <Input id="status-component-name" value={displayName} maxLength={100} required onChange={(e) => setDisplayName(e.target.value)} />
        </Field>
        <Field id="status-component-description" label={m.description}>
          <Input id="status-component-description" value={description} maxLength={200} onChange={(e) => setDescription(e.target.value)} />
        </Field>
        {sections.length > 0 && (
          <Field id="status-component-section" label={m.section}>
            <Select
              id="status-component-section"
              placeholder={m.noSection}
              value={sectionId}
              onChange={setSectionId}
              options={sections.map((s) => ({ value: s.id, label: s.title }))}
            />
          </Field>
        )}
        <Field id="status-component-kind" label={m.kind}>
          <Select
            id="status-component-kind"
            value={kind}
            onChange={(v) => setKind(KINDS.find((k) => k === v) ?? 'host')}
            options={KINDS.map((k) => ({ value: k, label: m.kinds[k] }))}
          />
        </Field>
        {kind === 'group' ? (
          <GroupField org={org} value={groupId} currentName={component?.target.group_name} onChange={setGroupId} />
        ) : (
          <ServerPicker org={org} value={hostId} currentName={component?.target.host_name} onChange={(id) => (setHostId(id), setCheckKey(''), setItem(''))} />
        )}
        {kind === 'check' && hostId && (
          <CheckFields org={org} hostId={hostId} checkKey={checkKey} item={item} onCheck={(k) => (setCheckKey(k), setItem(''))} onItem={setItem} />
        )}
        {error && (
          <p role="alert" className="text-xs text-[var(--px-crit)]">
            {error}
          </p>
        )}
        <div className="flex justify-end gap-2">
          <Button type="button" onClick={onClose}>
            {t.common.cancel}
          </Button>
          <Button type="submit" variant="primary" disabled={pending || !displayName.trim() || !targetReady}>
            {m.save}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}

function GroupField({ org, value, currentName, onChange }: { org: string; value: string; currentName?: string; onChange: (id: string) => void }) {
  const m = useT().statusPages.dialog;
  const groups = useMonitoringGroups(org);
  const list = groups.data?.groups ?? [];
  const missing = value !== '' && !list.some((g) => g.id === value);
  return (
    <Field id="status-component-group" label={m.group} hint={m.groupHelp}>
      <Select
        id="status-component-group"
        placeholder={m.group}
        required
        value={value}
        onChange={onChange}
        options={[...(missing ? [{ value, label: currentName ?? value }] : []), ...list.map((g) => ({ value: g.id, label: g.name }))]}
      />
    </Field>
  );
}

function CheckFields({
  org, hostId, checkKey, item, onCheck, onItem,
}: {
  org: string;
  hostId: string;
  checkKey: string;
  item: string;
  onCheck: (key: string) => void;
  onItem: (item: string) => void;
}) {
  const m = useT().statusPages.dialog;
  const checks = useHostChecks(org, hostId);
  const list = checks.data?.checks ?? [];
  const keys = [...new Set(list.map((c) => c.key))].sort();
  if (checkKey && !keys.includes(checkKey)) keys.unshift(checkKey);
  const items = [...new Set(list.filter((c) => c.key === checkKey).flatMap((c) => (c.values ?? []).map((v) => v.item)))].filter((i) => i !== '').sort();
  if (item && !items.includes(item)) items.unshift(item);
  return (
    <>
      <Field id="status-component-check" label={m.check}>
        <Select id="status-component-check" placeholder={m.check} required value={checkKey} onChange={onCheck} options={keys.map((k) => ({ value: k, label: k }))} />
      </Field>
      {checkKey && items.length > 0 && (
        <Field id="status-component-item" label={m.item}>
          <Select id="status-component-item" placeholder={m.allItems} value={item} onChange={onItem} options={items.map((i) => ({ value: i, label: i }))} />
        </Field>
      )}
    </>
  );
}
