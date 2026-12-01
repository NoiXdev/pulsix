import { useRef, useState, type ChangeEvent, type FormEvent } from 'react';
import { ImageUp, Trash2 } from 'lucide-react';
import { Button } from '../../ui/button.tsx';
import { Field } from '../../ui/field.tsx';
import { Input } from '../../ui/input.tsx';
import { Switch } from '../../ui/switch.tsx';
import { useToast } from '../../ui/toastContext.ts';
import { useStatusAppearanceWrites, useStatusLogo } from '../../api/hooks/useStatusPages.ts';
import type { StatusLabels, StatusPage } from '../../api/types.ts';
import { useT } from '../../i18n/useT.ts';
import { LABEL_KEYS, normalizeAccent, textOn, toBase64, trimLabels, type LabelSet } from './statusPagesLogic.ts';

/** The largest logo file the server takes (statuspages.MaxLogoInput). */
const MAX_LOGO_BYTES = 256 * 1024;

type Lang = 'en' | 'de';

/**
 * AppearanceCard is a page's look (plan 5C-1 R13): its logo, accent
 * colour, indexing switch and label overrides, with a live preview of the
 * public header that follows the unsaved form. The logo is saved on its
 * own as soon as it is picked; the rest with Save.
 */
export function AppearanceCard({
  org,
  page,
  defaults,
  canWrite,
}: {
  org: string;
  page: StatusPage;
  defaults: StatusLabels | undefined;
  canWrite: boolean;
}) {
  const t = useT();
  const a = t.statusPages.appearance;
  const toast = useToast();
  const writes = useStatusAppearanceWrites(org, page.id);
  const logo = useStatusLogo(org, page.id, page.logo_hash ?? '');
  const fileInput = useRef<HTMLInputElement>(null);
  const [accent, setAccent] = useState(page.accent_color ?? '');
  const [indexable, setIndexable] = useState(!!page.indexable);
  const [labels, setLabels] = useState<Record<Lang, LabelSet>>({ en: { ...page.labels?.en }, de: { ...page.labels?.de } });
  const [error, setError] = useState<string | null>(null);
  const [logoError, setLogoError] = useState<string | null>(null);
  const disabled = !canWrite || writes.update.isPending;
  const normalized = normalizeAccent(accent);
  const lang: Lang = page.language === 'de' ? 'de' : 'en';
  const logoSrc = page.logo_hash && logo.data ? `data:image/png;base64,${logo.data.data}` : null;

  async function onLogo(ev: ChangeEvent<HTMLInputElement>) {
    const file = ev.target.files?.[0];
    ev.target.value = '';
    if (!file) return;
    setLogoError(null);
    if (file.size > MAX_LOGO_BYTES) {
      setLogoError(a.logoTooLarge);
      return;
    }
    try {
      await writes.setLogo.mutateAsync(toBase64(await readBytes(file)));
      toast.show(a.logoSaved);
    } catch (err) {
      setLogoError(err instanceof Error ? err.message : a.logoFailed);
    }
  }

  async function onRemoveLogo() {
    setLogoError(null);
    try {
      await writes.removeLogo.mutateAsync();
      toast.show(a.logoRemoved);
    } catch (err) {
      setLogoError(err instanceof Error ? err.message : a.logoFailed);
    }
  }

  async function save(ev: FormEvent) {
    ev.preventDefault();
    setError(null);
    if (normalized === null) {
      setError(a.accentInvalid);
      return;
    }
    try {
      await writes.update.mutateAsync({ accent_color: normalized, indexable, labels: { en: trimLabels(labels.en), de: trimLabels(labels.de) } });
      toast.show(a.saved);
    } catch (err) {
      setError(err instanceof Error ? err.message : a.saveFailed);
    }
  }

  const setLabel = (l: Lang, k: (typeof LABEL_KEYS)[number], v: string) => setLabels((cur) => ({ ...cur, [l]: { ...cur[l], [k]: v } }));
  const banner = labels[lang].banner?.trim() || defaults?.[lang]?.banner || '';

  return (
    <div className="flex max-w-2xl flex-col gap-4 rounded-lg border border-border bg-card p-4">
      <p className="text-xs text-muted-foreground">{a.help}</p>

      <div className="flex flex-col gap-1">
        <span className="text-xs font-medium">{a.preview}</span>
        <span className="text-xs text-muted-foreground">{a.previewHelp}</span>
        <HeaderPreview name={page.name} accent={normalized || ''} logoSrc={logoSrc} banner={banner} />
      </div>

      <div className="flex flex-col gap-2">
        <span className="text-xs font-medium">{a.logo}</span>
        <span className="text-xs text-muted-foreground">{a.logoHelp}</span>
        <div className="flex flex-wrap items-center gap-2">
          {logoSrc ? <img src={logoSrc} alt={page.name} className="h-10 max-w-48 rounded border border-border bg-background object-contain p-1" /> : <span className="text-xs text-muted-foreground">{a.noLogo}</span>}
          {canWrite && (
            <>
              <input ref={fileInput} type="file" accept="image/png,image/jpeg" className="hidden" aria-label={a.uploadLogo} onChange={(ev) => void onLogo(ev)} />
              <Button type="button" variant="ghost" disabled={writes.setLogo.isPending} onClick={() => fileInput.current?.click()}>
                <ImageUp size={13} /> {page.logo_hash ? a.replaceLogo : a.uploadLogo}
              </Button>
              {page.logo_hash && (
                <Button type="button" variant="ghost" disabled={writes.removeLogo.isPending} onClick={() => void onRemoveLogo()}>
                  <Trash2 size={13} /> {a.removeLogo}
                </Button>
              )}
            </>
          )}
        </div>
        {logoError && (
          <p role="alert" className="text-xs text-[var(--px-crit)]">
            {logoError}
          </p>
        )}
      </div>

      <form className="flex flex-col gap-4" onSubmit={(ev) => void save(ev)}>
        <Field id="status-accent" label={a.accent} hint={normalized ? a.textOn(textOn(normalized)) : a.accentHelp} error={normalized === null ? a.accentInvalid : undefined}>
          <div className="flex items-center gap-2">
            <input
              type="color"
              aria-label={a.accentPicker}
              className="h-8 w-10 cursor-pointer rounded border border-border bg-background disabled:opacity-50"
              value={normalized || '#000000'}
              disabled={disabled}
              onChange={(ev) => setAccent(ev.target.value)}
            />
            <Input id="status-accent" className="w-32 font-mono" value={accent} maxLength={7} placeholder="#1a7f5a" disabled={disabled} onChange={(ev) => setAccent(ev.target.value)} />
            {accent && canWrite && (
              <Button type="button" variant="ghost" disabled={disabled} onClick={() => setAccent('')}>
                {a.clearAccent}
              </Button>
            )}
          </div>
        </Field>

        <label className="flex items-start gap-2 text-xs">
          <Switch checked={indexable} disabled={disabled} onCheckedChange={setIndexable} aria-label={a.indexable} />
          <span>
            <span className="font-medium">{a.indexable}</span>
            <span className="block text-muted-foreground">{a.indexableHelp}</span>
          </span>
        </label>

        <div className="flex flex-col gap-2">
          <span className="text-xs font-medium">{a.labels}</span>
          <span className="text-xs text-muted-foreground">{a.labelsHelp}</span>
          <div className="grid grid-cols-[minmax(0,10rem)_minmax(0,1fr)_minmax(0,1fr)] items-center gap-2 text-xs">
            <span />
            <span className="font-medium">{a.english}</span>
            <span className="font-medium">{a.german}</span>
            {LABEL_KEYS.map((k) => (
              <LabelRow key={k} name={a.labelNames[k]} keyName={k} labels={labels} defaults={defaults} disabled={disabled} onChange={setLabel} />
            ))}
          </div>
        </div>

        {error && (
          <p role="alert" className="text-xs text-[var(--px-crit)]">
            {error}
          </p>
        )}
        {canWrite && (
          <div className="flex justify-end">
            <Button type="submit" variant="primary" disabled={disabled || normalized === null}>
              {a.save}
            </Button>
          </div>
        )}
      </form>
    </div>
  );
}

/** readBytes reads a picked file. */
function readBytes(file: File): Promise<Uint8Array> {
  return new Promise((resolve, reject) => {
    const r = new FileReader();
    r.onload = () => resolve(new Uint8Array(r.result as ArrayBuffer));
    r.onerror = () => reject(r.error ?? new Error('read failed'));
    r.readAsArrayBuffer(file);
  });
}

function LabelRow({
  name,
  keyName,
  labels,
  defaults,
  disabled,
  onChange,
}: {
  name: string;
  keyName: (typeof LABEL_KEYS)[number];
  labels: Record<Lang, LabelSet>;
  defaults: StatusLabels | undefined;
  disabled: boolean;
  onChange: (l: Lang, k: (typeof LABEL_KEYS)[number], v: string) => void;
}) {
  return (
    <>
      <span>{name}</span>
      {(['en', 'de'] as const).map((l) => (
        <Input
          key={l}
          aria-label={`${name} (${l.toUpperCase()})`}
          value={labels[l][keyName] ?? ''}
          maxLength={40}
          placeholder={defaults?.[l]?.[keyName] ?? ''}
          disabled={disabled}
          onChange={(ev) => onChange(l, keyName, ev.target.value)}
        />
      ))}
    </>
  );
}

/**
 * HeaderPreview draws the top of the public page: the header (a band in
 * the accent colour when one is set) with the logo and the name, and the
 * banner as it reads when every system is operational.
 */
function HeaderPreview({ name, accent, logoSrc, banner }: { name: string; accent: string; logoSrc: string | null; banner: string }) {
  const band = accent ? { backgroundColor: accent, color: textOn(accent) === 'black' ? '#000000' : '#ffffff' } : undefined;
  return (
    <div className="flex flex-col gap-3 rounded-md border border-border bg-[#f6f7f9] p-4 text-[#1b1f27]" data-testid="status-header-preview">
      <div className={accent ? 'flex flex-wrap items-center gap-3 rounded-lg px-4 py-3' : 'flex flex-wrap items-center gap-3'} style={band}>
        {logoSrc && <img src={logoSrc} alt={name} className="block max-h-10 max-w-40 object-contain" />}
        <span className="text-lg font-semibold">{name}</span>
      </div>
      <div className="rounded-lg bg-[#17803f] px-4 py-2 text-sm font-semibold text-white">{banner}</div>
    </div>
  );
}
