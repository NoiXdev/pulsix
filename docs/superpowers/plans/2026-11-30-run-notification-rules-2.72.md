# Notification rules for webhook-triggered and manual runs (backlog 2.72) — implementation plan

**Goal:** close backlog row 2.72 (`grep -n "^| 2\.72 " docs/BACKLOG.md`) as the owner asked on 2026-11-30: a run started by a webhook trigger, or started by hand from a job template, tells notification channels about its outcome the same way a scheduled run does.

**Architecture:** two new rule owners beside the schedule — a webhook trigger (`trigger_notifications`) and a job template (`template_notifications`) — stored in `schedule_notifications`' merged per-channel shape. `notify.Service` gains `TriggerRules/SetTriggerRules` and `TemplateRules/SetTemplateRules`; `notify.Outbox.RunGroupFinished` picks exactly one owner per finished run group from how it (or its chain's root) was started and queues the existing `run.finished` event under that owner's rules, through the same outbox, dispatcher, renderers and delivery log. The event gains a `trigger` section and `run.trigger`. REST sub-resources `GET/PUT …/triggers/{id}/notifications` and `…/job-templates/{id}/notifications`; the SPA reuses the schedule's rule matrix on the trigger cards and the template's Settings tab.

**Spec:** backlog row 2.72; schedule rules in `docs/superpowers/specs/2026-09-18-v0.2c-automation-design.md` §7 (the backlog's "v0.2d"); chaining notifications in `docs/superpowers/specs/2026-11-16-job-chaining-design.md`; dry runs in the dry-run spec of 2026-11-22 (§1) and backlog 2.150.

## Global Constraints
- Layers per `CLAUDE.md`: handlers decode, call `notify.Service`, encode; no SQL outside stores and the outbox.
- Tests: `go test -race -timeout 900s ./internal/{notify,backup}/...`, `./internal/notify/presets/...`; `./internal/api/...` with `-timeout 1800s -run`; never `go test ./...`, `make test` or `internal/e2e`. Channels never dial out (rules tests only queue deliveries). No exact time compares.
- Migration **00151**, additive, self-contained (the controller may renumber it); RLS pair, composite foreign keys; backup fixture rows for both tables.
- sqlc via `make sqlc`, SPA client via `scripts/api-gen.sh`. SPA: en + de strings, no data fetching in `web/src/ui`.

## Rulings
- **R1 One owner per run, chosen by how the run started; no fallback and no union.** A scheduled run reports under its schedule's rules (unchanged), a webhook run under its trigger's, a manual run under its template's. A template's rules therefore never fire for its scheduled or webhook runs, and a trigger without rules does not fall back to its template's. — Why: a run yields at most one message per channel by construction, as the schedule's merged rows already promise; each editor covers an exact, nameable set of runs ("manual runs of this template", "runs of this trigger"); and it is how schedule rules behave today (they never cover manual runs). A union with per-channel dedup would make one channel's messages depend on two editors a reader must both open. — Cost if wrong: whoever wants *every* run of a template announced sets the template's rules plus each schedule's and trigger's; an opt-in "all runs of this template" flag is additive later.
- **R2 Categories: `failure`, `change`, `success`, with the schedule's meanings** (a cancelled run is a failure; change when any host changed). `skipped` is refused (400) on triggers and templates. — Why: a manual run is never skipped — a refused start fails in the starter's face; a trigger's skipped deliveries (`skipped_active`) are in its delivery log, and announcing them needs a new event kind and the delivery-kind CHECK widened. — Cost if wrong: a later row adds `skipped` for triggers additively (event kind, CHECK, enum).
- **R3 Dry runs never notify, under any owner, and there is no opt-in.** The outbox's existing `CheckMode` guard stays first. — Why: a dry run changed nothing and its starter is watching it (spec 2026-11-22 §1); every dry run is a manual run, so without the guard it would hit the template's rules. — Cost if wrong: an opt-in flag later.
- **R4 Retry-failed runs are manual runs and report under the template's rules,** whatever started the original (their follow-ups do not: R5, R12). — Why: the job layer records a retry as `manual` with no reference to the original's trigger; a retry is a person's (or an approved request's) action, exactly what the template's rules cover. Following the original's owner would need a new stored reference. — Cost if wrong: a retry of a webhook run is announced on the template's channels, not the trigger's.
- **R5 Follow-up runs report under their chain root's owner,** a retry's follow-ups included (they copy the original chain's root, R12), as schedule chains already do: root webhook → the trigger's rules, root manual → the root template's (`run_follow_ups.path[0]`). The event names the follow-up template and `follow_up_of`. A follow-up that is skipped or fails to start (`schedule.skipped`/`schedule.failed` with `follow_up_*` outcomes) keeps notifying only under a schedule root. — Why: those event kinds name a schedule, and widening them is its own change. — Cost if wrong: a webhook or manual chain whose follow-up never started shows that on the run page only.
- **R6 Permissions: reading rules needs the owner's read permission, replacing them the owner's write permission plus `channels.read`.** Template: `templates.read` / `templates.write`; trigger: the trigger route's own `triggerPerm` (for a template-run trigger `templates.read` / `templates.write`). Only template-run triggers carry rules; a repo-sync trigger answers 400. Schedules keep their current check (no `channels.read`), so no existing token loses a right. — Why: picking channels means seeing them; an assistant token with `templates.write` but no `channels.read` must not route messages blind. — Cost if wrong: one permission in two handlers.
- **R7 Storage mirrors `schedule_notifications`:** `trigger_notifications` and `template_notifications`, one row per (owner, channel) with every category that channel hears, CHECK `events <@ {failure,change,success}`, composite foreign keys to the owner and `notification_channels` with `ON DELETE CASCADE`, the RLS pair. A shared template's rules sit on the organization's projection row, so they belong to that organization. — Cost if wrong: none beyond a schema change.
- **R8 The event stays `run.finished` with key `run:<group>`.** New sections: `trigger {id, name}` on a webhook run (and a follow-up of one), and `run.trigger` (`schedule`, `webhook` or `manual`: how the run, or its chain's root, started). Placeholders `trigger.id`, `trigger.name`, `run.trigger`. Message title: the schedule's name, else the trigger's, else the template's; e-mail gains a `Trigger:` line. — Why: no new sender, kind or delivery CHECK; a body template can tell the sources apart. — Cost if wrong: one field more in the default JSON body.
- **R9 Rolling upgrade:** an older manager that finishes a webhook or manual run queues nothing (it does not read the new tables); an older dispatcher renders a new event with an empty schedule name in the title. Stop every manager before the new version starts, as for the other notification changes. — Cost if wrong: a missed or oddly titled message during the upgrade.
- **R10 SPA:** the schedule's channel × category matrix moves to `features/notifications/NotifyRuleEditor.tsx`, parameterised by its categories and the rules query and save mutation; the schedule editor keeps its behaviour. The template page's Settings tab shows "Notifications for manual runs"; each template-run trigger card (template Triggers tab and the Triggers dialog) shows "Notifications for this trigger's runs". Editable with `templates.write` and `channels.read`. — Cost if wrong: a component moves.
- **R11 No MCP change:** the assistant tools expose no schedule rules either. — Cost if wrong: a later tool.

## Review Focus
- One owner per run, no double message: a manual run of a template whose schedule and trigger have rules queues only the template's; a webhook run only the trigger's (`TestRunGroupFinishedPicksOneOwner`, notify SQL).
- Dry runs queue nothing under template or trigger rules (`TestRunGroupFinishedIgnoresDryRunsOfEveryOwner`).
- Chains: a follow-up of a webhook root and of a manual root report under the root's owner (`TestOutboxNotifiesChainedRunUnderRootTriggerAndTemplate`).
- `skipped` refused, unknown channel 400, deleted owner 404 (`TestRunRuleOwnersRefuseSkipped`, `TestReplaceRulesOnADeletedOwner`, `TestTriggerAndTemplateRulesRoundTrip`, API `TestTriggerNotificationRules`, `TestTemplateNotificationRules`).
- Permissions: viewer 403 on PUT, an assistant token with `templates.write` but no `channels.read` 403, repo-sync trigger 400 (API tests above).
- Text: title falls back to the trigger and template names (`TestComposeRunTitleFallsBack`, `TestRenderRunOfATriggerAndAManualRun`, preset goldens `run_webhook`, `run_manual`).

## Task 1: schema
**Files:** `internal/db/migrations/00151_run_notification_rules.sql`, `internal/db/queries/notifications.sql`, sqlc output, `internal/backup/fixture_test.go`.
- Queries: `List/Delete/Insert{Trigger,Template}Notification(s)`, `Notify{Trigger,Template}RuleChannels`, `NotifyTriggerContext`, `NotifyTemplateContext`.
- Commit `feat(db): notification rules for triggers and templates`.

## Task 2: notify rules service and store
**Files:** `internal/notify/{rules.go,store_sql.go,event.go}`, tests `rules_test.go`, `store_sql_test.go`.
- `RunCategories()`; `mergeRules(rules, allowed)`; `Service.{TriggerRules,SetTriggerRules,TemplateRules,SetTemplateRules}`; `RuleStore.{TriggerRules,ReplaceTriggerRules,TemplateRules,ReplaceTemplateRules}`.
- Commit `feat(notify): rule sets on triggers and templates`.

## Task 3: event and text
**Files:** `internal/notify/{event.go,render.go,compose.go,placeholders.go}`, `notifytest/events.go`, goldens (`-update`).
- `Event.Trigger *NamedRef`, `RunSummary.Trigger string`; title fallback; placeholders.
- Commit `feat(notify): name the trigger and the start of a run in its message`.

## Task 4: outbox owners
**Files:** `internal/notify/outbox.go`, `outbox_run.go` (the run.finished side, split out), `run_rules_sql_test.go`.
- `ruleOwner{kind,id}`; `RunGroupFinished` → schedule / trigger / template; `chainedRunFinished` for webhook and manual roots.
- Commit `feat(notify): report webhook and manual runs under their trigger's or template's rules`.

## Task 5: API
**Files:** `internal/api/run_notify_rules_handlers.go`, `internal/api/run_notify_rules_test.go`.
- Commit `feat(api): notification rules on triggers and templates`.

## Task 6: SPA
**Files:** `web/src/api/schema.d.ts` (generated), `web/src/api/hooks/useNotifications.ts`, `web/src/features/notifications/NotifyRuleEditor.tsx`, `web/src/features/schedules/ScheduleNotifications.tsx`, `web/src/features/triggers/TriggerNotifications.tsx`, `web/src/features/templates/{TemplateNotifications.tsx,TemplateSettingsTab.tsx,TemplateTriggersTab.tsx}`, `web/src/features/triggers/TriggersDialog.tsx`, i18n en/de, Vitest (`features/notifications/RunNotifications.test.tsx`, `TriggersDialog.test.tsx`).
- Commit `feat(web): notification rules on triggers and templates`.

## Task 7: docs
- Backlog 2.72 → done; `docs/upgrades.md` (migration 00151, skew). Commit `docs: backlog 2.72 done`.

## Fix round 1 (review of 2026-11-30)
- **R12 (finding 1, coordinator's ruling: keep) A retry's follow-ups keep the original chain's rule set.** A retry is manual and reports under its template's rules (R4), but `RetryFailedInto` copies the original group's `run_follow_ups` with their `root_trigger`, `root_ref` and `path`, so the follow-ups it starts report under the original root's owner (R5): a retried webhook run's follow-ups under the trigger, a retried manual run's under the original root template, a retried scheduled run's under the schedule (as before 2.72). — Why: the same semantics schedule chains already have, and no stored chain context changes. — Cost if wrong: walking `trigger_ref` up to the retry as root later, which changes the schedule case too. The template and trigger hints say so. Pinned by `TestRetryFollowUpsKeepTheOriginalChainsRules`.
- **Finding 2:** `TestDeepManualChainUsesTheRootTemplate` (depth 2, `path = [root, mid]`, different rules on each; mutation-checked against `path[len-1]`).
- **Finding 3:** `TestRunNotificationRulesRefuseAnotherOrganizationsChannel` (API, both owners: 400, nothing stored) and `TestSharedTemplateRulesStayInTheirOrganization` (two organizations' projections of one shared definition).
- **R13 (finding 5) A sample run names one origin.** The base sample is a scheduled run; save-time JSON validation renders run.finished once per origin (`sampleRunOrigins`: scheduled, webhook, manual) with hostile variants. Pinned by `TestSampleRunEventsCarryOneOrigin`.
- **Finding 6:** the template hint names runs started by an approved run request.
- **Finding 7:** the editor's strings live in `notifications.ruleEditor` (EN/DE); `schedules.notifications` keeps only the schedule's title and empty text.
- **Finding 4** (user docs in noix-docs) is the coordinator's.
