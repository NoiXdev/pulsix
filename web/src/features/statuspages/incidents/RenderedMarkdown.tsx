/**
 * RenderedMarkdown shows an incident update as the status page shows it.
 * `html` is never built here: it is what the manager's Markdown renderer
 * returned (the preview endpoint or an update's `body_html`), the same
 * renderer the public page uses, which escapes everything outside a fixed
 * allow-list of tags (plan 5B R14, R15; pinned by its fuzz test). This is
 * the only place the admin GUI inserts HTML it did not build itself.
 */
export function RenderedMarkdown({ html, className = '' }: { html: string; className?: string }) {
  return (
    <div
      className={`text-sm break-words [&_a]:text-primary [&_a]:underline [&_code]:rounded [&_code]:bg-muted [&_code]:px-1 [&_code]:font-mono [&_code]:text-xs [&_p]:my-1 [&_ul]:my-1 [&_ul]:list-disc [&_ul]:pl-5 ${className}`}
      dangerouslySetInnerHTML={{ __html: html }}
    />
  );
}
