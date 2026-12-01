import { useState } from 'react';
import { useIncidentPreview } from '../../../api/hooks/useIncidents.ts';
import { useT } from '../../../i18n/useT.ts';
import { RenderedMarkdown } from './RenderedMarkdown.tsx';

/**
 * MarkdownField is the text of an incident update with a Write / Preview
 * switch. The preview asks the manager to render the text, so it shows
 * exactly what the status page will (plan 5B R15).
 */
export function MarkdownField({
  org,
  id,
  label,
  value,
  onChange,
}: {
  org: string;
  id: string;
  label: string;
  value: string;
  onChange: (v: string) => void;
}) {
  const m = useT().incidents.markdown;
  const preview = useIncidentPreview(org);
  const [mode, setMode] = useState<'write' | 'preview'>('write');

  function show(next: 'write' | 'preview') {
    setMode(next);
    if (next === 'preview' && value.trim()) preview.mutate(value);
  }

  return (
    <div className="flex flex-col gap-1">
      <div className="flex items-center justify-between gap-2">
        <label htmlFor={id} className="text-xs font-medium">
          {label}
        </label>
        <div role="radiogroup" aria-label={m.mode} className="flex gap-1">
          {(['write', 'preview'] as const).map((v) => (
            <button
              key={v}
              type="button"
              role="radio"
              aria-checked={mode === v}
              className={`rounded-md border px-2 py-0.5 text-xs ${mode === v ? 'border-primary text-primary' : 'border-border text-muted-foreground'}`}
              onClick={() => show(v)}
            >
              {v === 'write' ? m.write : m.preview}
            </button>
          ))}
        </div>
      </div>
      {mode === 'write' ? (
        <textarea
          id={id}
          className="min-h-28 rounded-md border border-border bg-background p-2 text-sm"
          value={value}
          onChange={(e) => onChange(e.target.value)}
          maxLength={5000}
          required
          aria-describedby={`${id}-help`}
        />
      ) : (
        <div role="region" aria-label={m.preview} className="min-h-28 rounded-md border border-border bg-background p-2">
          {!value.trim() ? (
            <p className="text-xs text-muted-foreground">{m.empty}</p>
          ) : preview.isError ? (
            <p role="alert" className="text-xs text-[var(--px-crit)]">
              {m.previewFailed}
            </p>
          ) : preview.data ? (
            <RenderedMarkdown html={preview.data.html} />
          ) : (
            <p className="text-xs text-muted-foreground">…</p>
          )}
        </div>
      )}
      <p id={`${id}-help`} className="text-xs text-muted-foreground">
        {m.help}
      </p>
    </div>
  );
}
