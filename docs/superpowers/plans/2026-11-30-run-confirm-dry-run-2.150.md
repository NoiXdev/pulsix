# Confirm every run start, offer a dry run (backlog 2.150) — implementation plan

**Goal:** close backlog row 2.150 (`grep -nE "^\| 2\.150 " docs/BACKLOG.md`): every GUI action that starts a run first shows what will run and offers **Start run**, **Start as dry run** and **Cancel**.

**Architecture:** server: the template run and retry-failed routes take optional `check_mode` (+ `diff`); schedules and collected trigger runs get their own `…/dry-run` routes; every dry run is an ordinary manual check-mode run (3.126), so the claim, worker, run view and notifications need nothing new. SPA: a presentational `ui/run-start.tsx` (facts list + the three buttons), and in `features/runs/start/` the template start form (enrollment preview, follow-ups, facts, buttons) that the template confirm dialog, the playbook page's Run… and the host page's Run template… share, plus a generic `RunStartDialog` for retry, schedule and trigger. No migration.

**Spec:** the backlog row (owner request 2026-11-30). Builds on 3.126 (`docs/superpowers/specs/2026-11-22-playbook-dry-run-design.md`) and 2.130 (run requests with `check_mode`).

## Global Constraints
- Go layering per `CLAUDE.md`; targeted `go test -race -timeout 900s ./internal/<pkg>/...`, `internal/api` with `-timeout 1800s -run …`; `golangci-lint run` on touched packages; OpenAPI client via `web/scripts/api-gen.sh`.
- SPA: `src/ui` presentational only (no `src/api` value imports); en + de ("Probelauf", German "du"); `npx vitest run <files>`, `npm run lint`, `npx tsc --noEmit`.
- Every Vitest entry-point test pins: confirm → real run (no `check_mode`), dry run → `check_mode: true`, cancel → nothing sent.
- No migration, no stored-data or agent protocol change.

## Rulings
- **R1 What counts as a run-starting action:** template runs (templates list menu, template page header, playbook page Run…, playbook Used-by menu, host page and host row Run template…), Retry failed on the run page, a schedule's Run now, a settling trigger's collected Run now, and the ad-hoc command dialog. Out: approving a run request (the approval page is the review, and dry run is the request's own `check_mode`, part of the approved picture), the playbook Dry run tab's start (it is a dry run), a trigger's test call (keeps its own confirmation; it tests the delivery path, not the template), host operations (connection test, bootstrap, key rotation) and repository syncs (system jobs, not playbook runs). — Why: these are the actions that run a playbook against hosts. — Cost if wrong: one more caller of the shared parts.
- **R2 One shared dialog, folded into the dialogs that exist.** `ui/run-start.tsx` holds the presentational facts list and the three buttons; `features/runs/start/` holds `RunTemplateStartForm` (template runs: facts, agent-enrollment hosts, follow-ups field, buttons) and `RunStartDialog` (facts + buttons for retry, schedule, trigger). `RunWithFollowUpsDialog` becomes `RunTemplateConfirmDialog` (every template start now asks, not only those with follow-ups); the playbook page's Run… and the host page's Run template… keep their template select and show the form under it; the agent-enrollment question moves into the form as a fact line ("Enrols the agent on: a, b") instead of a second dialog; the ad-hoc dialog is already the confirmation and gets only the dry-run note (R5). — Why: owner's "one dialog", never two stacked. — Cost if wrong: layout only.
- **R3 Focus starts on Cancel; Enter never starts a run.** Both start buttons are `type="button"` (no implicit form submission); in a dialog without fields Cancel takes the initial focus, in one with fields the first field does. — Why: same as the app's `ConfirmProvider` ("Enter never confirms by accident"); a reflex Enter on a run is the costly mistake. — Cost if wrong: one extra Tab for keyboard users.
- **R4 Dry run per entry point.** Template run and retry-failed: optional `check_mode` and `diff` on the existing body (those bodies refuse unknown fields, so an older manager answers 422 instead of running for real). Schedule Run now and the trigger's collected run: new routes `POST …/schedules/{id}/dry-run` and `POST …/triggers/{id}/pending/dry-run` with `{diff?}` — their real routes take no body, and an older manager would ignore a `check_mode` there and run for real, while an unknown path answers 404/405. — Cost if wrong: two extra routes to keep.
- **R5 Ad-hoc commands get no dry run.** The command runs through the shell module, which check mode skips: a dry run would report every host skipped and prove nothing. The dialog says so under its buttons. — Cost if wrong: an option nobody can use is missing.
- **R6 Every dry run is a manual check-mode run** (trigger `manual`, the person as actor, no trigger reference), as 3.126 requires (`checkRunRequest`: only a manual run is a dry run). So a schedule's dry run records no schedule run (history, overlap guard and the schedule's notifications see real runs only) and a trigger's dry run records nothing on its deliveries; **the collected run keeps waiting** and starts for real at its time. Both use the schedule's / collected values (limit, extra vars, their untrusted marks) and pass the same checks as the real start (a trigger's values against secret names, 2.139). — Why: keeps one rule for what a dry run is; a dry run must not count as the schedule's run or use up a trigger's window. — Cost if wrong: the run list does not link the dry run to its schedule or trigger; the audit row names them.
- **R7 A dry run starts no follow-ups** (skipped, not dry-chained): 3.126 and 2.130 already rule so (`a dry run has no follow-ups`); `follow_ups` together with `check_mode` is 422. The form keeps the follow-ups field for the real start and says "A dry run starts no follow-ups" next to the buttons when the template has any. A retry dry run copies no follow-ups. — Why: chaining dry runs would need check mode carried through the chain and every follow-up's claim. — Cost if wrong: a person expecting a dry chain sees only the first template checked.
- **R8 A dry run enrols no agents.** Check runs mint no enrollment tokens (2.131); the template run and retry routes skip the enrollment confirmation for `check_mode` and refuse `enroll_host_ids` with it (422); the dry run needs only `jobs.run`, like 3.126. — Cost if wrong: none for safety (no token is minted either way).
- **R9 Permission: a dry run needs exactly what the real start of the same entry point needs** (template run and retry `jobs.run`; schedule `templates.write` + `jobs.run`; collected trigger run the test call's permission). 3.126 decided the same (`jobs.run`, no interactive session required).
- **R10 `diff` defaults to true with `check_mode`; `diff` without `check_mode` is 422** (2.130's rule). The SPA sends only `check_mode: true` (diff on by default).
- **R11 Audit:** a dry run's row says "started dry run of …" and carries `check_mode: true` and `diff` in its meta; a real start is unchanged.
- **R12 Retrying a dry run stays refused** (409, 3.126): its failures are no reason to change hosts. Retrying a real run's failed hosts as a dry run is allowed; it repeats an approved request's extra vars like the real retry.
- **R13 Assistant tools are unchanged.** They never call these routes; they ask through run requests, where `request_run` already takes `check_mode` (2.130). `request_retry` stays without it (a retry request takes no overrides); the assistant can ask for a dry run of the failed hosts with `request_run` and `host_ids`.
- **R14 What the dialog shows:** template with playbook, source and targets (the template page's facts line, `TemplateFacts`), the one host for a host-page start, the hosts the run enrols agents on, the follow-ups (editable field as before); a retry: template, failed host count and the note that schedule/webhook overrides are not repeated; a schedule: template, the schedule's limit and the **names** of its extra vars overrides (values stay in the schedule form); a collected trigger run: trigger, template and how many deliveries it collected (the values are sealed and untrusted, not shown). The Template page's separate **Dry run** button (the playbook's Dry run tab with tags and host choice) stays.

## Review Focus
1. A dry run from any entry point never runs for real: the job has `check_mode` (`TestTemplateRunDryRun`, `TestRetryFailedDryRun`, `TestScheduleDryRun`, `TestTriggerPendingDryRun`).
2. A trigger's dry run leaves the collected run waiting and its deliveries untouched (`TestTriggerPendingDryRun`); a repo-sync trigger's is 422.
3. A schedule's dry run records no schedule run (`TestScheduleDryRun`).
4. `follow_ups` or `enroll_host_ids` with `check_mode`, and `diff` without it, are 422 (`TestTemplateRunDryRunRefusals`).
5. SPA: Cancel sends nothing, Enter on the dialog starts nothing, dry run sends `check_mode: true` (each entry point's test).

## Task 1: Server — template run and retry with check_mode
**Files:** `internal/jobs/service.go` (`RetryFailedInto`: check overrides allowed, validated by `checkRunRequest`, no follow-ups copied), its test; `internal/api/job_handlers.go` (bodies, `runDryRunOverrides` helper, audit), `internal/api/run_dry_run_test.go` (new).
- [ ] Tests first: jobs `TestRetryFailedIntoCheckMode` (job row check_mode, no follow-ups copied); API `TestTemplateRunDryRun`, `TestTemplateRunDryRunRefusals`, `TestRetryFailedDryRun`. Commit `feat(jobs,api): start a template run or a retry as a dry run`.

## Task 2: Server — schedule and collected trigger dry runs
**Files:** `internal/schedules/service.go` (`DryRunNow`), test; `internal/triggers/settle_fire.go` (`DryRunPending`), test; `internal/api/schedule_handlers.go`, `trigger_pending_handlers.go`, tests in `run_dry_run_test.go`.
- [ ] Tests first: `TestScheduleDryRun` (check-mode manual job, schedule's limit/vars, no schedule run recorded, permission), `TestTriggerPendingDryRun` (pending row and deliveries unchanged, job check_mode, repo sync 422, viewer 403). Commit `feat(schedules,triggers,api): dry-run a schedule and a collected trigger run`.

## Task 3: OpenAPI client
- [ ] `web/scripts/api-gen.sh`; hooks take `checkMode` (`useRunTemplateById`, `useRetryFailedJobs`) and new `useDryRunScheduleNow`, `useDryRunPendingTrigger`. Commit `feat(web): api hooks for dry-run starts`.

## Task 4: SPA — shared parts and template starts
**Files:** `web/src/ui/run-start.tsx` (+test), `web/src/features/runs/start/{RunTemplateStartForm.tsx,RunTemplateConfirmDialog.tsx,RunStartDialog.tsx}` (+tests), `useRunTemplate.tsx`, `RunPlaybookButton.tsx`, `RunTemplateDialog.tsx`; remove `RunWithFollowUpsDialog.tsx`; i18n `runs.start.*` en/de.
- [ ] Tests: dialog buttons and focus; template confirm: run / dry run / cancel / enrol hosts line / follow-ups; playbook Run…; host Run template…; templates list and header. Commit `feat(web): confirm every template run and offer a dry run`.

## Task 5: SPA — retry, schedule, trigger, ad-hoc
**Files:** `RunSidebar.tsx`, `ScheduleEditor.tsx`, `PendingRun.tsx`, `AdhocDialog.tsx`, tests, i18n.
- [ ] Tests per entry point (run / dry / cancel; repo-sync trigger hides dry run with its reason; ad-hoc shows the note). Commit `feat(web): confirm retries, schedule and trigger starts with a dry-run choice`.

## Task 6: Docs
- [ ] Backlog 2.150 → done; `docs/upgrades.md` note (new body fields refused by older managers; new routes 404 there). Commit `docs: backlog 2.150 done`.
