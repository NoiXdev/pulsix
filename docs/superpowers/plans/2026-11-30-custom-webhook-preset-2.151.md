# Custom webhook trigger preset (backlog 2.151) — implementation plan

**Goal:** close backlog row 2.151 (`grep -nE "^\| 2\.151 " docs/BACKLOG.md`): a webhook trigger sender preset `custom` whose auth (`hmac`/`token`), signature header, signature prefix and (with `hmac`) timestamp header are the trigger's own settings, so a sender that signs like Pulsix under its own header names (the a3b hub: `X-Hub-Signature-256: sha256=<hex HMAC of "<ts>.<body>">` with `X-Hub-Timestamp`) can trigger runs. Fixed presets unchanged.

**Architecture:** `internal/triggers` resolves a trigger's signature arrangement per trigger (`Trigger.spec()`): the fixed preset's (`preset()`, unchanged) or, for `custom`, one built from three new `Trigger`/`Input` fields. `verify`, `Auth()`, `SignatureHeader()`, the new `SignaturePrefix()` and the test delivery's signing go through it. Migration 00185 widens the preset CHECK and adds `job_triggers.signature_prefix`; the store writes and, for `custom` only, reads back `auth`, `signature_header`, `signature_prefix`. API, trigger requests (picture), MCP tools and the SPA form, card, snippets and request picture carry the fields.

**Spec:** the owner's implementer brief of 2026-11-30 (its "Decided" section binding); backlog row 2.151.

## Global Constraints
- Go layering per `CLAUDE.md`; `go test -race -timeout 900s ./internal/<pkg>/...`, `internal/api` with `-timeout 1800s -run …`; `golangci-lint run` + `gofmt -s -l` on touched packages; sqlc and the OpenAPI client regenerated, never hand-edited.
- Fixed presets behave and validate exactly as today; their existing tests stay untouched and green.
- Migration additive (widen a CHECK, add a column with a constant default); self-contained, number 00185.
- SPA: en + de; `npx vitest run <files>`, `npm run lint`, `npx tsc --noEmit`.

## Rulings
- **R1 Domain fields `CustomAuth`, `CustomSignatureHeader`, `CustomSignaturePrefix`** on `Trigger` and `Input`; empty for every fixed preset. — Why: `Auth()`/`SignatureHeader()` already name the resolved values; the prefix "Custom" says the field is only the custom preset's setting. — Cost if wrong: a rename.
- **R2 Package `Sign(p Preset, …)` stays; `Trigger.Sign(secret, ts, body)` is added** and the test delivery uses it; `Sign` becomes `Trigger{Preset: p}.Sign(…)`. — Why: brief wants signing by spec; four existing tests call `Sign(preset, …)` and must stay untouched. — Cost if wrong: none (one extra wrapper).
- **R3 Request/response names `auth`, `signature_header`, `signature_prefix`.** The trigger body, trigger request bodies and MCP args take them (custom only); the response already carries `auth` and `signature_header` for every preset and now also `signature_prefix` (the resolved one, e.g. `sha256=` for pulsix). — Why: one name per concept in and out. — Cost if wrong: an API rename before anyone relies on it.
- **R4 `signature_prefix` is stored for `custom` only (`''` otherwise); `auth`/`signature_header`/`signature_prefix` are read back only for a `custom` row.** — Why: fixed rows keep deriving from the preset; an older manager that edits a custom trigger into a fixed preset leaves a stale prefix that the new reader ignores (no CHECK that would turn that edit into a 500). — Cost if wrong: a backfill later.
- **R5 Validation (`checkSender`, new file):** custom needs auth `hmac`/`token` and a signature header; both header names match `headerNameRE`, differ case-insensitively and are stored canonical (`http.CanonicalHeaderKey`); the signature header is none of `Host`, `Cookie`, `Content-Length`, `Content-Type`, `Transfer-Encoding`, `Connection`, `Forwarded`, `X-Forwarded-*`, `X-Real-Ip`; the prefix is printable ASCII, at most 32 characters and **does not start with a space** (the presented value is trimmed, so such a prefix could never match); the timestamp header is allowed for `pulsix` and `custom`+`hmac`. A fixed preset with any custom field is refused. The pulsix timestamp header stays stored as given (unchanged behaviour). — Cost if wrong: a refused input to relax later.
- **R6 An update request's patch that switches to a fixed preset drops the custom fields it leaves out** (`mergeTriggerPatch`); one that names them with a fixed preset is refused. A REST PUT is a full replacement, so it needs no such rule. — Why: otherwise an assistant could never move a custom trigger to a fixed preset without three extra "clear" fields. — Cost if wrong: an assistant has to clear fields explicitly.
- **R7 Picture (`TriggerState`): `auth` and `signature_prefix` are filled for `custom` only (omitempty), `signature_header` from the trigger's spec.** — Why: the canonical JSON and fingerprint of every fixed-preset picture (open requests during an upgrade) stay unchanged. — Cost if wrong: an open request re-renders once.
- **R8 Version skew accepted, no gate.** An older manager reads a custom row fine (List/Get/settle/GUI: `toTrigger` does not check the preset; the old SPA labels an unknown preset with its value). Only that trigger's deliveries fail auth on an older manager (uniform 404, `rejected_auth`), its test call is rejected, and editing it there is refused (422 on the preset). `docs/upgrades.md` says: create custom triggers once every manager runs this release. — Cost if wrong: deliveries of a custom trigger fail while an old manager takes traffic.
- **R9 SPA snippet:** the curl snippet signs with the trigger's `signature_prefix` (falling back to the old header heuristic when absent); the vector is pinned in Go (`TestVerifyCustomHub`), the snippet test pins the layout (prefix, both header names, `<ts>.<body>`). — Why: the snippet is shell text; Vitest cannot run `openssl`. — Cost if wrong: none for the server.
- **R10 The SPA form shows the timestamp header for `pulsix` and `custom`+`hmac` only** (today also github/gitea, which the server refuses). — Why: brief; showing an input the server always refuses is a bug.

## Rulings, fix round 1 (review `2.151-review.md`)
- **R11 The deny list also refuses the hop-by-hop headers a proxy strips** (`Te`, `Trailer`, `Upgrade`, `Keep-Alive`, `Proxy-Authorization`, `Proxy-Connection`, `Proxy-Authenticate`); `User-Agent` and `Referer` stay allowed. — Why: controller's ruling (finding 2): a trigger waiting for a header that never reaches Pulsix could never authenticate, so it is refused when saved. — Cost if wrong: a sender that really uses one of them behind no proxy needs another header.
- **R12 The package `Sign(preset, …)` panics for a preset without a fixed arrangement (custom or unknown)** instead of signing with nothing configured; `Trigger.Sign` is the way to sign a custom trigger. Chosen over an error return: only tests call it, an error would change the signature four untouched tests use, and a call with `custom` is a programming error. — Cost if wrong: a future production caller would crash on a misuse a test should have caught.
- **R13 An update request's patch that moves the trigger to a preset (or custom auth) that takes no timestamp header clears a timestamp header it leaves out** (`triggers.TakesTimestampHeader`: pulsix, or custom with hmac); one the patch names explicitly is kept and refused by the service. This also applies to pulsix → another fixed preset, which was refused before. — Why: controller's ruling (finding 4), symmetric with R6. — Cost if wrong: an assistant's move silently drops the replay protection, which the picture shows the approver.
- **R14 The curl snippet writes a prefix with shell syntax as a single-quoted word** (`"X-Sig: "'v1!'"$sig"`, a `'` as `'\''`); a prefix of letters, digits, spaces and `=._:/+,-` stays inside the double quotes, so the fixed presets' snippets read as before. — Why: finding 1, `!` (history expansion) and `$` must stay literal when pasted. — Cost if wrong: a less readable snippet for odd prefixes only.
- **R15 The snippet's signing lines run under `sh`** in Vitest (curl replaced by a function that prints its arguments, `body`/`ts` replaced by the hub vector) and must print the Go-pinned header; skipped where `sh` or `openssl` is missing. Replaces R9's layout-only check (finding 5).

## Review Focus
1. The hub delivery is accepted through the real HTTP path, its variants rejected with the uniform answer (`TestHookCustomPresetHub` in `internal/api`; unit `TestVerifyCustom`).
2. Fixed presets: unchanged verify and validation (existing `auth_test.go`, `service_test.go` untouched; `TestCheckSenderFixedPresetRefusesCustomFields`).
3. Header rules: reserved names, same-name pair, canonical storage, prefix rules (`TestCustomPresetValidation`).
4. Store round trip incl. update and a custom → fixed switch (`TestStoreCustomPresetRoundTrip`); backup fixture row.
5. Picture shows the custom arrangement; fixed-preset pictures unchanged (`TestTriggerPictureCustom`).

## Task 1: Domain, verify, validation
**Files:** `internal/triggers/trigger.go`, `auth.go`, `sender.go` (new: `spec`, `checkSender`), `service.go` (`build`), `receive.go` (test delivery), tests `custom_preset_test.go`.
- [x] Tests first: `TestVerifyCustom` (hub accepted, case-insensitive prefix, every rejection of the brief, token right/wrong), `TestSignCustomRoundTrip`, `TestCustomPresetValidation`, `TestCheckSenderFixedPresetRefusesCustomFields`, canonical storage. Commit `feat(triggers): custom sender preset`.

## Task 2: Migration and store
**Files:** `internal/db/migrations/00185_trigger_custom_preset.sql`, `internal/db/queries/triggers.sql`, sqlc, `store_sql.go`, `store_sql_test.go`, `internal/backup/fixture_test.go`.
- [x] `TestStoreCustomPresetRoundTrip`; backup tests. Commit `feat(triggers,db): store the custom preset's settings`.

## Task 3: API, trigger requests, MCP
**Files:** `internal/api/trigger_dto.go`, `trigger_request_handlers.go`, tests; `internal/runrequests/trigger.go`, `resolve_trigger.go`, `resolve_trigger_picture.go`, tests; `internal/mcp/tools_trigger.go`, test.
- [x] `TestHookCustomPresetHub` (create via API, hub POST triggered, bad signature/unknown id uniform 404), DTO fields; `TestTriggerPictureCustom`, merge rule R6; MCP create/update carry the fields. Commit `feat(api,runrequests,mcp): custom trigger preset`.

## Task 4: SPA
**Files:** `web/src/api` (regenerated), `features/triggers/{presets.ts,TriggerForm.tsx,snippets.ts,TriggersDialog.tsx}`, `features/runs/TriggerRequestSections.tsx`, i18n en/de, tests.
- [x] Form shows/hides custom fields and the timestamp header, sends the custom body; snippet; request picture row. Commit `feat(web): custom trigger preset`.

## Task 5: Docs
- [x] Backlog 2.151 → done; `docs/upgrades.md` (migration, skew note). Commit `docs: backlog 2.151 done`.
