# Retry-failed of a triggered run keeps the run's overrides (backlog 2.55) — implementation plan

**Goal:** close backlog row 2.55 (`grep -nE "^\| 2\.55 " docs/BACKLOG.md`): retrying the failed hosts of a schedule's or webhook's run (real retry and `/retry-failed/dry-run`) reuses that run's limit and extra vars with the same untrusted-source judgement, instead of the template's own values.

**Architecture:** a real (not dry) run whose overrides came from a schedule or a webhook is marked at enqueue (`jobs.keep_overrides`). When such a run ends `failed` or `error`, the terminal transition keeps its sealed payload instead of wiping it and stamps `overrides_kept_until = finished_at + 7 days`; every other terminal job is wiped as before. The reaper wipes kept payloads past their time. A retry asks `runrequests.Service.RetryOverrides` what it repeats: an approved run request's extra vars first (unchanged), else the job's kept overrides, opened in manager memory, checked again against the template and the failed hosts, and re-sealed into the retry job's own payload. The API exposes only `overrides_kept_until`; the run view says "keeps this run's values until …". Migration 00175 (two columns on `jobs`).

**Spec:** the backlog row (owner request 2026-11-30). Builds on 2.150 (`2026-11-30-run-confirm-dry-run-2.150.md`: `untrusted_source` sealed with the overrides, retry dry runs) and spec 2026-11-25 A (a run request's retry repeats its extra vars, `runrequests.RetryRunOverrides`).

## Global Constraints
- Go layering per `CLAUDE.md`; targeted `go test -race -timeout 900s ./internal/<pkg>/...`, `internal/api` with `-timeout 1800s -run …`; `golangci-lint run` and `gofmt -s -l` on touched packages; sqlc via `make sqlc`, OpenAPI client via `web/scripts/api-gen.sh`.
- Migration 00175 is additive; the backup fixture's jobs row sets both new columns; no new table, so no new RLS policy (jobs keeps its own).
- No time compares at ns precision against Postgres: tests compare with a tolerance.
- SPA: `src/ui` presentational only; en + de; `npx vitest run <files>`, `npm run lint`, `npx tsc --noEmit`.

## Rulings
- **R1 Kept on the finished job's own sealed payload, with an explicit expiry.** No copy: the payload stays sealed under the job's own AAD and key; `overrides_kept_until` (finished_at + 7 days) says until when. The reaper's sweep wipes the payload once that time has passed, and the retry never reads one past it, whether or not the sweep ran. — Why: the payload already has the lifecycle the owner asked for (same key, never served by the API, gone with the organization, in backups like a queued job's payload today); copying at enqueue is impossible after the run ends. — Cost if wrong: a column on jobs.
- **R2 Which runs keep their values:** a real run whose overrides a schedule (a person's or an approved schedule request's values) or a webhook trigger set, or a retry that repeats kept values (so a retry of that retry repeats them again), carrying a limit or extra vars, ending `failed` or `error`. A succeeded, cancelled or dry run is wiped at its end as before. Producers say so with `RunOverrides.KeepForRetry` (not sealed, `json:"-"`); the queue decides with the template at enqueue. — Why: only a failed or errored run offers a retry; a dry run is never retried. — Cost if wrong: one more condition.
- **R3 A run whose extra vars set a secret-typed field keeps nothing** (only a person's schedule can: webhooks and every assistant request refuse secret values); its retry uses the template's own values as today and the run view says so. Keeping a secret value at rest after its run ends is a security trade-off, so the owner decided it. **Owner decision 2026-11-30: C**, keep nothing for such a run. The rejected options were A (keep the sealed secret on the job for the 7-day window too) and B (keep only the non-secret values and take the secret ones from the schedule's current values at the retry). — Cost if wrong: such a retry runs with the template's values, as before this item. Switching to A means dropping the `setsSecret` condition in `keepsOverrides`.
- **R4 The window is 7 days** (`jobs.KeptOverridesFor`), fixed. — Why: a retry follows its failure within hours or days; a week covers a weekend and a holiday without keeping untrusted payload values around for the life of the run record. — Cost if wrong: a constant.
- **R5 Opened only in manager memory at the retry's enqueue,** to check them again and re-seal them under the retry job's own AAD; never returned by the API, never shown in the GUI, never logged. The claim of the retry then opens its own payload as for any run. — Why: the AAD binds a payload to its job, so a retry cannot reuse the ciphertext, and the checks below need the values. Deviation from "decrypt only at the retry's claim": the same thing a schedule's enqueue already does with its own sealed values. — Cost if wrong: none for exposure.
- **R6 The retry carries the run's limit, extra vars and untrusted marks with their recorded source** (a payload without one is judged by the original job's trigger); its scope is the failed hosts and its zones are gated on the kept limit, the run's own effective limit — a schedule's or webhook's limit replaces the template's, so the template's limit could leave a failed host out. — Cost if wrong: a failed host matched by the run's limit but not the template's would not run.
- **R7 Checked again at the retry:** the template's override checks (`ValidateOverrides`, with secrets refused and the limit held to plain host patterns for an untrusted part, as at the webhook's receive), and, for untrusted extra vars, the secret-shadow check on the failed hosts (2.139). A refusal refuses the retry with 422 naming the variable, never a value, like a run request's retry; the retry does not silently fall back to the template's values. The claim re-checks untrusted values as for any run.
- **R8 After the window the retry uses the template's values** (today's behaviour), and the run view says which applies from `overrides_kept_until`. A person who confirms the dialog in the very minute the window ends gets the template's values. — Cost if wrong: one retry with template values, as before this item.
- **R9 A run request's own values win** (`RetryOverrides` asks the request first); an approved retry *request* (assistant) is unchanged and repeats only its request's values. — Why: the approved picture does not show kept values; adding them would change what a person approved. — Cost if wrong: an assistant's retry of a webhook run uses the template's values.
- **R10 Mixed versions:** an older manager wipes the payload at every terminal transition, so a run it finishes keeps nothing (its retry uses the template's values); an older manager retrying a run a newer one kept ignores the kept values and never sweeps them (a newer manager's sweep does, and the retry never reads one past its time). Documented in `docs/upgrades.md`.
- **R11 API:** the job detail gets `overrides_kept_until` (date-time, absent when nothing is kept). Nothing else about the values.
- **R12 GUI:** for a schedule or webhook run whose values are kept and not past their time, the note next to Retry failed and in the retry dialog says "Retry keeps this run's limit and extra vars until <date>"; otherwise the old note stays.

### Fix round 1 (review 2026-11-30)
- **R13 (F1) Kept only when there is something to retry:** the run's stats must name at least one failed or unreachable host (a JSON list); otherwise its payload is wiped at the end as before. The run view shows "kept until" only beside an enabled Retry failed. Test: `TestTerminateKeepsRetryOverrides` (error without stats, empty lists, a non-list), `never says kept until beside a disabled retry`.
- **R14 (F3)** The reaper's call of the sweep is pinned by `TestReaperSweepWipesExpiredKeptOverrides`.
- **R15 (F4, controller ruling) A retry never extends the window:** a retry repeating kept values inherits the kept time of the run it retries as a cap (`jobs.overrides_kept_cap`). It keeps them until `LEAST(finished_at + 7 days, cap)` and keeps nothing once the cap has passed, so a chain's values are at rest at most 7 days after its first failure. Tests: `TestRetryKeepsNoLongerThanTheRunItRetries`, `TestRetryFailedIntoKeepsAndGatesOnTheKeptLimit`.
- **R16 (F5, controller ruling) Field types are judged again at the retry:** a kept value whose field has become secret since the run refuses the retry with the 422 that names the variable, for every source, a person's schedule values included. Test: `TestKeptRetryOverridesRefuseAFieldNowSecret`.
- **R17 (F6) The refusal says what to do:** it ends "; to run with the template's own values, start the template directly". The retry question shows it localized (`keptRefusal`). There is no automatic fallback (R7 stands).
- **R18 (F8, controller ruling) A deleted source ends what its runs kept:** kept runs and the retries repeating their values record the schedule or webhook trigger the values came from (`jobs.overrides_source_ref`). The reaper's sweep wipes the kept payloads whose source no longer exists and ends their kept time. Disabling a trigger or pausing a schedule changes nothing. — Cost: between the delete and the next reaper pass (10 s by default) a retry can still repeat the values. Test: `TestSweepWipesKeptOverridesOfADeletedSource`.
- **R19 (F9, controller ruling, no change):** a `jobs.run` user can replay a schedule's non-secret values on the run's failed hosts, which the schedule's own Run now would need `templates.write` for. This is accepted: the values were set by someone with `templates.write`, and the retry is narrowed to hosts that already ran them. The controller informs the owner.
- **R20 (F10)** `overrides_kept_until` stays set after expiry as a record; a past time means the values are gone, and the API doc says so. The SPA judges it on the server's clock (`serverNow`) and shows it in the person's zone and language.
- **R21 (F7, no change)** A successful retry leaves the original's kept payload until its own time: it is non-secret, sealed and bounded, and a second retry of the original stays possible.

## Review Focus
1. A succeeded, cancelled or dry run wipes its payload at the end; a kept failed run keeps it with an expiry (`TestTerminateKeepsRetryOverrides`).
2. A run that set a secret-typed field keeps nothing (`TestEnqueueKeepOverridesSecretField`).
3. The sweep wipes a kept payload past its time and only then (`TestSweepWipesExpiredKeptOverrides`); a retry past the time reads nothing even unswept (`TestKeptOverridesExpired`).
4. Retry and retry dry run of a webhook run carry its extra vars, limit and webhook source (`TestRetryFailedKeepsWebhookOverrides`, `TestRetryFailedIntoKeepsAndGatesOnTheKeptLimit`).
5. A kept untrusted value that now shadows a secret, or targets a field that became secret, refuses the retry with 422 (`TestKeptRetryOverridesRefusals`, and through the API in `TestRetryFailedKeepsWebhookOverrides`).
6. The API never serves the values (`TestRetryFailedKeepsWebhookOverrides`); a run past its time or with a secret field retries with the template's values (`TestRetryFailedWithoutKeptValuesUsesTheTemplates`).

## Task 1: Migration, store, enqueue mark
**Files:** `internal/db/migrations/00175_jobs_kept_overrides.sql`, `internal/db/queries/jobs.sql`, `internal/jobs/{run_request.go,service.go,store_sql*.go,kept_overrides.go}`, backup fixture.
- [x] Tests: `TestEnqueueKeepOverrides` (schedule/webhook real run marked; manual, dry run, no values unmarked), `TestEnqueueKeepOverridesSecretField`. Commit `feat(jobs): mark runs whose overrides a retry may keep`.

## Task 2: Terminal keep, sweep, read
**Files:** `internal/jobs/{rotation.go (clearPayload),reaper.go,kept_overrides.go}`.
- [x] Tests: `TestTerminateKeepsRetryOverrides`, `TestSweepWipesExpiredKeptOverrides`, `TestKeptOverrides` / `TestKeptOverridesExpired`. Commit `feat(jobs): keep a failed triggered run's overrides for its retry`.

## Task 3: Retry repeats kept values
**Files:** `internal/jobs/service.go` (`RetryFailedInto` gate and keep), `internal/runrequests/{retry_overrides.go,retry_kept.go,ports.go,sources.go}`, `internal/schedules/service.go`, `internal/triggers/settle.go`, `internal/app/app.go`.
- [x] Tests: runrequests `TestKeptRetryOverrides`, `TestKeptRetryOverridesRefusals`, `TestRetryOverridesFallsBackToKeptValues`; API `TestRetryFailedKeepsWebhookOverrides`, `TestRetryFailedWithoutKeptValuesUsesTheTemplates`. Commit `feat(runrequests,api): retry a triggered run with its kept overrides`.

## Task 4: API field, client, GUI
**Files:** `internal/api/job_handlers.go`, generated client, `retryValues.ts` (`retryNote`), `RunSidebar.tsx`, `RetryStartDialog.tsx`, i18n en/de, `RunDetailPage.test.tsx`.
- [x] Commit `feat(web): say when a retry keeps the run's values`.

## Task 5: Docs
- [x] Backlog 2.55 → done; `docs/upgrades.md`. Commit `docs: backlog 2.55 done`.
