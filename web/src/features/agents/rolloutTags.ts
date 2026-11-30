/** parseTags reads the rollout link dialog's tag field: key=value pairs
 * separated by commas. Empty is undefined (the server's default tag
 * rollout=<name>); a malformed pair is null. */
export function parseTags(raw: string): { key: string; value: string }[] | undefined | null {
  const parts = raw
    .split(',')
    .map((p) => p.trim())
    .filter(Boolean);
  if (parts.length === 0) return undefined;
  const out: { key: string; value: string }[] = [];
  for (const p of parts) {
    const i = p.indexOf('=');
    if (i <= 0) return null;
    out.push({ key: p.slice(0, i).trim(), value: p.slice(i + 1).trim() });
  }
  return out;
}

/** expiryFrom is the link's expiry days after now, as RFC 3339. */
export function expiryFrom(now: Date, days: number): string {
  return new Date(now.getTime() + days * 24 * 60 * 60 * 1000).toISOString();
}
