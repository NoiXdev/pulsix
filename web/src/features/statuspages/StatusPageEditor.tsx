import { useState, type FormEvent } from 'react';
import { Link, useNavigate, useParams } from '@tanstack/react-router';
import { ArrowLeft, Copy, ExternalLink, Trash2 } from 'lucide-react';
import { Button } from '../../ui/button.tsx';
import { Pill } from '../../ui/badge.tsx';
import { Field } from '../../ui/field.tsx';
import { Input } from '../../ui/input.tsx';
import { Select } from '../../ui/Select.tsx';
import { Switch } from '../../ui/switch.tsx';
import { Section } from '../../ui/detail-layout.tsx';
import { QueryLoading } from '../../ui/QueryState.tsx';
import { useQueryGuard } from '../../ui/useQueryGuard.tsx';
import { useConfirm } from '../../ui/confirmContext.ts';
import { useToast } from '../../ui/toastContext.ts';
import { useCopy } from '../../ui/useCopy.ts';
import { useOrg } from '../../api/hooks/useOrgs.ts';
import { useDeleteStatusPage, useStatusPage, useUpdateStatusPage } from '../../api/hooks/useStatusPages.ts';
import type { StatusAddress, StatusPage } from '../../api/types.ts';
import { may } from '../../lib/roles.ts';
import { useT } from '../../i18n/useT.ts';
import { ComponentsCard } from './ComponentsCard.tsx';
import { SectionsCard } from './SectionsCard.tsx';
import { AppearanceCard } from './AppearanceCard.tsx';
import { DomainCard } from './DomainCard.tsx';
import { SubscriptionsCard } from './SubscriptionsCard.tsx';

/**
 * StatusPageEditor is one status page (plan 5A-1): its settings with the
 * Published switch and the address, its sections, and its components with
 * the state each would show now. A viewer sees it read-only.
 */
export function StatusPageEditor() {
  const t = useT();
  const s = t.statusPages;
  const { org, id } = useParams({ strict: false }) as { org: string; id: string };
  const orgInfo = useOrg(org);
  const role = orgInfo.data?.org.role;
  const canRead = may(role, 'statuspages.read');
  const canWrite = may(role, 'statuspages.write');
  const page = useStatusPage(org, id, !!orgInfo.data && canRead);
  const orgGuard = useQueryGuard(orgInfo);
  const guard = useQueryGuard(page);
  if (orgGuard) return orgGuard;
  if (!orgInfo.data) return <QueryLoading />;
  if (!canRead) return <p className="text-sm text-muted-foreground">{s.noAccess}</p>;
  if (guard) return guard;
  if (!page.data) return <QueryLoading />;
  const p = page.data.page;

  return (
    <div className="flex flex-col gap-8">
      <div className="flex flex-col gap-2">
        <Link to="/o/$org/status-pages" params={{ org }} className="inline-flex items-center gap-1 text-xs text-muted-foreground hover:text-foreground">
          <ArrowLeft size={12} /> {s.editor.back}
        </Link>
        <div className="flex flex-wrap items-center gap-3">
          <h1 className="text-xl font-semibold">{p.name}</h1>
          <Pill tone={p.published ? 'ok' : 'unknown'}>{p.published ? s.published : s.draft}</Pill>
        </div>
      </div>
      <Section id="general" title={s.editor.general}>
        {/* Keyed on the saved values it edits, so a save (or another
            editor's) resets the form to what the server holds, while a
            logo upload or an appearance save, which stamp updated_at
            too, leave unsaved edits alone (5C-1 fix round 1, finding 2). */}
        <GeneralForm
          key={JSON.stringify([p.slug, p.name, p.description, p.published, p.language, p.timezone])}
          org={org}
          page={p}
          address={page.data.address}
          canWrite={canWrite}
        />
      </Section>
      <Section id="appearance" title={s.appearance.title}>
        {/* Keyed on the saved appearance (not updated_at), so a logo
            upload does not reset unsaved colour or label edits. */}
        <AppearanceCard
          key={JSON.stringify([p.accent_color, p.indexable, p.labels])}
          org={org}
          page={p}
          defaults={page.data.label_defaults}
          canWrite={canWrite}
        />
      </Section>
      <Section id="domain" title={s.domain.title}>
        <DomainCard org={org} pageId={p.id} canWrite={canWrite} />
      </Section>
      <Section id="subscriptions" title={s.subscriptions.title}>
        <SubscriptionsCard org={org} pageId={p.id} canWrite={canWrite} />
      </Section>
      <Section id="components" title={s.componentsList.title}>
        <ComponentsCard org={org} pageId={p.id} canWrite={canWrite} />
      </Section>
      <Section id="sections" title={s.sections.title}>
        <SectionsCard org={org} pageId={p.id} canWrite={canWrite} />
      </Section>
    </div>
  );
}

function GeneralForm({ org, page, address, canWrite }: { org: string; page: StatusPage; address: StatusAddress; canWrite: boolean }) {
  const t = useT();
  const s = t.statusPages;
  const e = s.editor;
  const copy = useCopy();
  const toast = useToast();
  const confirm = useConfirm();
  const navigate = useNavigate();
  const update = useUpdateStatusPage(org, page.id);
  const remove = useDeleteStatusPage(org);
  const [name, setName] = useState(page.name);
  const [description, setDescription] = useState(page.description);
  const [slug, setSlug] = useState(page.slug);
  const [language, setLanguage] = useState<string>(page.language);
  const [timezone, setTimezone] = useState(page.timezone);
  const [published, setPublished] = useState(page.published);
  const [error, setError] = useState<string | null>(null);
  const disabled = !canWrite || update.isPending;

  async function save(ev: FormEvent) {
    ev.preventDefault();
    setError(null);
    try {
      await update.mutateAsync({ name: name.trim(), description, slug: slug.trim(), language, timezone: timezone.trim(), published });
      toast.show(e.saved);
    } catch (err) {
      setError(err instanceof Error ? err.message : e.saveFailed);
    }
  }

  async function onDelete() {
    if (!(await confirm({ message: e.deleteConfirm(page.name), confirmLabel: e.deletePage, destructive: true }))) return;
    try {
      await remove.mutateAsync(page.id);
      toast.show(e.deleted);
      void navigate({ to: '/o/$org/status-pages', params: { org } });
    } catch (err) {
      toast.show(err instanceof Error ? err.message : e.deleteFailed, 'destructive');
    }
  }

  return (
    <form className="flex max-w-2xl flex-col gap-3 rounded-lg border border-border bg-card p-4" onSubmit={(ev) => void save(ev)}>
      <div className="flex flex-col gap-1">
        <span className="text-xs font-medium">{e.address}</span>
        {page.url ? (
          <span className="inline-flex min-w-0 items-center gap-1">
            <code className="truncate font-mono text-xs">{page.url}</code>
            <Button type="button" variant="ghost" aria-label={s.copy} onClick={() => void copy(page.url, s.copied)}>
              <Copy size={13} />
            </Button>
            <a href={page.url} target="_blank" rel="noreferrer noopener" className="inline-flex items-center gap-1 text-xs text-muted-foreground hover:text-foreground">
              <ExternalLink size={12} /> {s.open}
            </a>
          </span>
        ) : (
          address.reason && <span className="text-xs text-[var(--px-warn)]">{s.noAddress[address.reason]}</span>
        )}
      </div>
      <label className="flex items-start gap-2 text-xs">
        <Switch checked={published} disabled={disabled} onCheckedChange={setPublished} aria-label={e.published} />
        <span>
          <span className="font-medium">{e.published}</span>
          <span className="block text-muted-foreground">{e.publishedHelp}</span>
        </span>
      </label>
      <Field id="status-edit-name" label={e.name}>
        <Input id="status-edit-name" value={name} maxLength={100} required disabled={disabled} onChange={(ev) => setName(ev.target.value)} />
      </Field>
      <Field id="status-edit-description" label={e.description} hint={e.descriptionHelp}>
        <textarea
          id="status-edit-description"
          className="min-h-16 rounded-md border border-border bg-background px-2 py-1.5 text-sm disabled:opacity-50"
          value={description}
          maxLength={500}
          disabled={disabled}
          onChange={(ev) => setDescription(ev.target.value)}
        />
      </Field>
      <Field id="status-edit-slug" label={s.create.slug} hint={slug !== page.slug ? e.slugChangeNote : s.create.slugHelp}>
        <Input id="status-edit-slug" className="font-mono" value={slug} maxLength={40} required disabled={disabled} onChange={(ev) => setSlug(ev.target.value)} />
      </Field>
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
        <Field id="status-edit-language" label={s.create.language}>
          <Select
            id="status-edit-language"
            value={language}
            disabled={disabled}
            onChange={setLanguage}
            options={['en', 'de'].map((l) => ({ value: l, label: s.languages[l] }))}
          />
        </Field>
        <Field id="status-edit-timezone" label={s.create.timezone} hint={s.create.timezoneHelp}>
          <Input id="status-edit-timezone" className="font-mono" value={timezone} required disabled={disabled} onChange={(ev) => setTimezone(ev.target.value)} />
        </Field>
      </div>
      {error && (
        <p role="alert" className="text-xs text-[var(--px-crit)]">
          {error}
        </p>
      )}
      {canWrite && (
        <div className="flex justify-between gap-2">
          <Button type="button" variant="ghost" disabled={remove.isPending} onClick={() => void onDelete()}>
            <Trash2 size={13} /> {e.deletePage}
          </Button>
          <Button type="submit" variant="primary" disabled={disabled || !name.trim() || !slug.trim()}>
            {e.save}
          </Button>
        </div>
      )}
    </form>
  );
}
