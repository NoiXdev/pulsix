import { useState, type FormEvent } from 'react';
import { useNavigate } from '@tanstack/react-router';
import { Dialog } from '../../ui/dialog.tsx';
import { Button } from '../../ui/button.tsx';
import { Field } from '../../ui/field.tsx';
import { Input } from '../../ui/input.tsx';
import { Select } from '../../ui/Select.tsx';
import { useCreateStatusPage } from '../../api/hooks/useStatusPages.ts';
import { useT } from '../../i18n/useT.ts';
import { statusSlug } from './statusPagesLogic.ts';

/** The browser's own time zone, the likeliest one for the page's history;
 * UTC when the browser does not say. */
function browserZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
  } catch {
    return 'UTC';
  }
}

/** CreateStatusPageDialog creates an unpublished page (name, address,
 * language, time zone) and opens its editor. The address is suggested from
 * the name until somebody types one. */
export function CreateStatusPageDialog({ org, onClose }: { org: string; onClose: () => void }) {
  const t = useT();
  const m = t.statusPages.create;
  const navigate = useNavigate();
  const create = useCreateStatusPage(org);
  const [name, setName] = useState('');
  const [slug, setSlug] = useState('');
  const [slugTouched, setSlugTouched] = useState(false);
  const [language, setLanguage] = useState('en');
  const [timezone, setTimezone] = useState(browserZone);
  const [error, setError] = useState<string | null>(null);
  const shownSlug = slugTouched ? slug : statusSlug(name);

  async function submit(e: FormEvent) {
    e.preventDefault();
    setError(null);
    try {
      const res = await create.mutateAsync({ name: name.trim(), slug: shownSlug.trim(), language, timezone: timezone.trim() });
      onClose();
      void navigate({ to: '/o/$org/status-pages/$id', params: { org, id: res.page.id } });
    } catch (err) {
      setError(err instanceof Error ? err.message : m.failed);
    }
  }

  return (
    <Dialog open onClose={onClose} title={m.title}>
      <form className="flex flex-col gap-3" onSubmit={(e) => void submit(e)}>
        <Field id="status-page-name" label={m.name}>
          <Input id="status-page-name" value={name} maxLength={100} required onChange={(e) => setName(e.target.value)} />
        </Field>
        <Field id="status-page-slug" label={m.slug} hint={m.slugHelp}>
          <Input
            id="status-page-slug"
            className="font-mono"
            value={shownSlug}
            maxLength={40}
            required
            onChange={(e) => {
              setSlugTouched(true);
              setSlug(e.target.value);
            }}
          />
        </Field>
        <Field id="status-page-language" label={m.language}>
          <Select
            id="status-page-language"
            value={language}
            onChange={setLanguage}
            options={['en', 'de'].map((l) => ({ value: l, label: t.statusPages.languages[l] }))}
          />
        </Field>
        <Field id="status-page-timezone" label={m.timezone} hint={m.timezoneHelp}>
          <Input id="status-page-timezone" className="font-mono" value={timezone} required onChange={(e) => setTimezone(e.target.value)} />
        </Field>
        {error && (
          <p role="alert" className="text-xs text-[var(--px-crit)]">
            {error}
          </p>
        )}
        <div className="flex justify-end gap-2">
          <Button type="button" onClick={onClose}>
            {t.common.cancel}
          </Button>
          <Button type="submit" variant="primary" disabled={create.isPending || !name.trim() || !shownSlug.trim()}>
            {m.submit}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}
