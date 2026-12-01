import { useId } from 'react';
import { Input } from '../../ui/input.tsx';
import { Label } from '../../ui/label.tsx';
import { useT } from '../../i18n/useT.ts';
import { useStatusPages } from '../../api/hooks/useStatusPages.ts';

export type Visibility = 'internal' | 'public';

/** VisibilityValue is what the section edits; the dialog keeps it while
 * the operator switches back and forth, and sends the public fields only
 * for a public window. */
export interface VisibilityValue {
  visibility: Visibility;
  title: string;
  text: string;
  pageIds: string[];
}

/** VisibilitySection is the window dialog's Visibility part (plan 5A-3
 * R12): internal, or public with a title and text written for the public
 * and the status pages that announce it. Pages are listed published or
 * not, so one can be prepared. `canPublish` (statuspages.write) gates the
 * public option; `orphaned` says a stored public window lost its last
 * page (R7). */
export function VisibilitySection({
  org,
  value,
  onChange,
  canPublish,
  canReadPages,
  orphaned,
}: {
  org: string;
  value: VisibilityValue;
  onChange: (v: VisibilityValue) => void;
  canPublish: boolean;
  canReadPages: boolean;
  orphaned: boolean;
}) {
  const t = useT().maintenance.dialog.visibility;
  const id = useId();
  const isPublic = value.visibility === 'public';
  const pages = useStatusPages(org, isPublic && canReadPages);
  const pageList = pages.data?.pages ?? [];
  const set = (patch: Partial<VisibilityValue>) => onChange({ ...value, ...patch });
  const toggle = (pageId: string) =>
    set({ pageIds: value.pageIds.includes(pageId) ? value.pageIds.filter((p) => p !== pageId) : [...value.pageIds, pageId] });

  return (
    <fieldset className="flex flex-col gap-2 rounded-md border border-border p-3" disabled={!canPublish && isPublic}>
      <legend className="px-1 text-xs font-medium">{t.legend}</legend>
      <div role="radiogroup" aria-label={t.legend} className="flex gap-1">
        {(['internal', 'public'] as const).map((v) => (
          <button
            key={v}
            type="button"
            role="radio"
            aria-checked={value.visibility === v}
            disabled={v === 'public' && !canPublish}
            className={`rounded-md border px-2.5 py-1 text-xs disabled:opacity-50 ${value.visibility === v ? 'border-primary text-primary' : 'border-border text-muted-foreground'}`}
            onClick={() => set({ visibility: v })}
          >
            {v === 'public' ? t.public : t.internal}
          </button>
        ))}
      </div>
      <p className="text-xs text-muted-foreground">{isPublic ? t.publicHint : t.internalHint}</p>
      {!canPublish && <p className="text-xs text-muted-foreground">{t.notAllowed}</p>}
      {isPublic && (
        <>
          {orphaned && (
            <p role="status" className="text-xs text-[var(--px-warn)]">
              {t.orphaned}
            </p>
          )}
          <Label htmlFor={`${id}-title`}>{t.title}</Label>
          <Input id={`${id}-title`} value={value.title} onChange={(e) => set({ title: e.target.value })} required maxLength={100} />
          <Label htmlFor={`${id}-text`}>{t.text}</Label>
          <textarea
            id={`${id}-text`}
            className="min-h-20 rounded-md border border-border bg-background p-2 text-xs"
            value={value.text}
            onChange={(e) => set({ text: e.target.value })}
            maxLength={2000}
            aria-describedby={`${id}-text-hint`}
          />
          <p id={`${id}-text-hint`} className="text-xs text-muted-foreground">
            {t.textHint}
          </p>
          <div role="group" aria-label={t.pages} className="flex flex-col gap-1">
            <span className="text-xs font-medium">{t.pages}</span>
            {pages.isSuccess && pageList.length === 0 && <p className="text-xs text-muted-foreground">{t.noPages}</p>}
            {pageList.map((p) => (
              <label key={p.id} className="flex items-center gap-2 text-xs">
                <input type="checkbox" checked={value.pageIds.includes(p.id)} onChange={() => toggle(p.id)} />
                <span>{p.name}</span>
                {!p.published && <span className="text-muted-foreground">{t.unpublished}</span>}
              </label>
            ))}
          </div>
        </>
      )}
    </fieldset>
  );
}
