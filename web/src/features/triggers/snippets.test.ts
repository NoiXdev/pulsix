import { execFileSync } from 'node:child_process';
import { createHmac } from 'node:crypto';
import { describe, expect, it } from 'vitest';
import { snippets } from './snippets.ts';
import { en } from '../../i18n/en/index.ts';

const HUB_BODY = '{"etag":"W/\\"x\\"","generatedAt":"2026-11-30T10:00:00.000Z"}';

function hasShellAndOpenssl(): boolean {
  try {
    execFileSync('sh', ['-c', 'command -v openssl'], { stdio: 'ignore' });
    return true;
  } catch {
    return false;
  }
}

/** runSnippet runs a curl snippet under sh with curl printing its
 * arguments, one per line; body and ts replace the snippet's sample body
 * and current time. */
function runSnippet(snippet: string, v: { body?: string; ts?: string; secret: string }): string[] {
  let script = snippet;
  if (v.body !== undefined) script = script.replace(/^body='.*'$/m, `body='${v.body.replace(/'/g, `'\\''`)}'`);
  if (v.ts !== undefined) script = script.replace('ts=$(date +%s)', `ts=${v.ts}`);
  const out = execFileSync('sh', ['-c', `curl() { for a in "$@"; do printf '%s\\n' "$a"; done; }\n${script}`], {
    env: { PATH: process.env.PATH ?? '/usr/bin:/bin', SECRET: v.secret },
    encoding: 'utf8',
  });
  return out.split('\n');
}

const base = { url: 'https://pulsix.example.test/api/v1/hooks/jobs/7d2f', signature_header: 'X-Pulsix-Signature-256', timestamp_header: '' };

describe('trigger snippets', () => {
  it('signs the body in the curl snippet for HMAC presets', () => {
    const s = snippets({ ...base, preset: 'pulsix', auth: 'hmac' }, en);
    expect(s.curl).toContain('openssl dgst -sha256 -hmac "$SECRET"');
    expect(s.curl).toContain('X-Pulsix-Signature-256: sha256=$sig');
    expect(s.curl).toContain(base.url);
    expect(s.curl).not.toContain('?token=');
  });

  it('signs "<timestamp>.<body>" when a timestamp header is set', () => {
    const s = snippets({ ...base, preset: 'pulsix', auth: 'hmac', timestamp_header: 'X-Pulsix-Timestamp' }, en);
    expect(s.curl).toContain('ts=$(date +%s)');
    expect(s.curl).toContain(`printf '%s.%s' "$ts" "$body"`);
    expect(s.curl).toContain('X-Pulsix-Timestamp: $ts');
  });

  it('sends the token in a header for token presets and names the provider settings', () => {
    const s = snippets({ ...base, preset: 'gitlab', auth: 'token', signature_header: 'X-Gitlab-Token' }, en);
    expect(s.curl).toContain('X-Gitlab-Token: $SECRET');
    expect(s.gitlab).toContain('Secret token');
    expect(s.gitlab).toContain('<the trigger secret>');
    expect(snippets({ ...base, preset: 'github', auth: 'hmac', signature_header: 'X-Hub-Signature-256' }, en).github).toContain('application/json');
  });

  // The a3b hub's delivery, the vector internal/triggers pins
  // (custom_preset_test.go, hubSig): the snippet signs "<ts>.<body>" and
  // sends it after the configured prefix in the configured header.
  it('signs a custom HMAC trigger with its own headers and prefix', () => {
    const s = snippets(
      { ...base, preset: 'custom', auth: 'hmac', signature_header: 'X-Hub-Signature-256', signature_prefix: 'sha256=', timestamp_header: 'X-Hub-Timestamp' },
      en,
    );
    expect(s.curl).toContain(`printf '%s.%s' "$ts" "$body"`);
    expect(s.curl).toContain('openssl dgst -sha256 -hmac "$SECRET"');
    expect(s.curl).toContain('X-Hub-Timestamp: $ts');
    expect(s.curl).toContain('X-Hub-Signature-256: sha256=$sig');
    expect(s.curl).not.toContain('X-Pulsix');
    const body = '{"etag":"W/\\"x\\"","generatedAt":"2026-11-30T10:00:00.000Z"}';
    const sig = createHmac('sha256', 'hub-secret').update(`1796032800.${body}`).digest('hex');
    expect(`sha256=${sig}`).toBe('sha256=8eb06763befd995619a252a08d42ce80d243b1588c433d41e23063a87ade614b');
  });

  it('uses no prefix for a custom trigger without one', () => {
    const plain = snippets({ ...base, preset: 'custom', auth: 'hmac', signature_header: 'X-Signature' }, en);
    expect(plain.curl).toContain('X-Signature: $sig');
    const token = snippets({ ...base, preset: 'custom', auth: 'token', signature_header: 'Authorization', signature_prefix: 'Token ' }, en);
    expect(token.curl).toContain('Authorization: Token $SECRET');
  });

  // Fix round 1: a prefix with shell syntax is a single-quoted word, so
  // "!" (bash history expansion inside double quotes), "$", backticks and
  // quotes stay literal when the snippet is pasted into a shell.
  it('single-quotes a prefix with shell syntax', () => {
    const bang = snippets({ ...base, preset: 'custom', auth: 'hmac', signature_header: 'X-Sig', signature_prefix: 'v1!' }, en);
    expect(bang.curl).toContain(`-H "X-Sig: "'v1!'"$sig"`);
    const odd = snippets({ ...base, preset: 'custom', auth: 'token', signature_header: 'X-Key', signature_prefix: `a!b$c'd"\`` }, en);
    expect(odd.curl).toContain(`-H "X-Key: "'a!b$c'\\''d"\`'"$SECRET"`);
  });

  // Fix round 1: the snippet's own signing lines run under sh against the
  // vector internal/triggers pins, with curl replaced by a function that
  // prints its arguments.
  it.skipIf(!hasShellAndOpenssl())('produces the header the server accepts when run', () => {
    const s = snippets(
      { ...base, preset: 'custom', auth: 'hmac', signature_header: 'X-Hub-Signature-256', signature_prefix: 'sha256=', timestamp_header: 'X-Hub-Timestamp' },
      en,
    );
    const args = runSnippet(s.curl, { body: HUB_BODY, ts: '1796032800', secret: 'hub-secret' });
    expect(args).toContain('X-Hub-Timestamp: 1796032800');
    expect(args).toContain('X-Hub-Signature-256: sha256=8eb06763befd995619a252a08d42ce80d243b1588c433d41e23063a87ade614b');
    const odd = snippets({ ...base, preset: 'custom', auth: 'token', signature_header: 'X-Key', signature_prefix: `a!b$c'd"\`` }, en);
    expect(runSnippet(odd.curl, { secret: 'hub-secret' })).toContain(`X-Key: a!b$c'd"\`hub-secret`);
  });
});
