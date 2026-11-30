import type { Messages } from '../../i18n/types.ts';

export interface SnippetInput {
  url: string;
  preset: string;
  auth: string;
  signature_header: string;
  /** The prefix the server reports; a custom preset's is exactly this
   * (absent: none), a fixed preset's falls back to its known value. */
  signature_prefix?: string;
  timestamp_header?: string;
}

export interface Snippets {
  curl: string;
  github: string;
  gitlab: string;
  gitea: string;
}

/** shellQuoted escapes text for a double-quoted shell word: a custom
 * prefix is any printable ASCII, so `"`, `$`, a backtick or a backslash in
 * it must stay text when the snippet is pasted into a shell. */
function shellQuoted(text: string): string {
  return text.replace(/[\\"$`]/g, (c) => `\\${c}`);
}

/** snippets renders copy-ready sender configurations. The secret is never
 * embedded: every snippet reads $SECRET, which the operator sets from the
 * once-shown value. No query-string token (spec §3). The field names the
 * GitHub, GitLab and Gitea snippets spell out are the sender's own
 * interface labels and stay as they are; only the placeholder for the
 * secret is the GUI's own text. */
export function snippets(t: SnippetInput, m: Messages): Snippets {
  const placeholder = m.triggers.secretPlaceholder;
  const ts = t.timestamp_header ?? '';
  const custom = t.preset === 'custom';
  let curl: string;
  if (t.auth === 'hmac') {
    const prefix = custom ? (t.signature_prefix ?? '') : (t.signature_prefix ?? (t.signature_header === 'X-Gitea-Signature' ? '' : 'sha256='));
    const signed = ts ? `printf '%s.%s' "$ts" "$body"` : `printf '%s' "$body"`;
    curl = [
      `body='{"ref":"refs/heads/main"}'`,
      ...(ts ? ['ts=$(date +%s)'] : []),
      `sig=$(${signed} | openssl dgst -sha256 -hmac "$SECRET" | sed 's/^.* //')`,
      `curl -X POST ${JSON.stringify(t.url)} \\`,
      `  -H 'Content-Type: application/json' \\`,
      ...(ts ? [`  -H "${ts}: $ts" \\`] : []),
      `  -H "${t.signature_header}: ${shellQuoted(prefix)}$sig" \\`,
      `  --data "$body"`,
    ].join('\n');
  } else {
    const prefix = custom ? (t.signature_prefix ?? '') : (t.signature_prefix ?? (t.signature_header === 'Authorization' ? 'Bearer ' : ''));
    const value = `${shellQuoted(prefix)}$SECRET`;
    curl = [
      `curl -X POST ${JSON.stringify(t.url)} \\`,
      `  -H 'Content-Type: application/json' \\`,
      `  -H "${t.signature_header}: ${value}" \\`,
      `  --data '{"ref":"refs/heads/main"}'`,
    ].join('\n');
  }
  return {
    curl,
    github: `Payload URL: ${t.url}\nContent type: application/json\nSecret: ${placeholder}\nEvents: Just the push event`,
    gitlab: `URL: ${t.url}\nSecret token: ${placeholder}\nTrigger: Push events`,
    gitea: `Target URL: ${t.url}\nHTTP method: POST\nPOST content type: application/json\nSecret: ${placeholder}`,
  };
}
