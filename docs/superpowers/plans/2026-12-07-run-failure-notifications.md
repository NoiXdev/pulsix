# Run failure notifications: template rules for every run, org run rules (backlog 2.157) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** a failed cron, webhook or follow-up run can reach a channel through its template's rules ("all runs") or the organization's run rules, each channel told once per run, and the personal in-app "Run failed" notice is on by default.

**Architecture:** migration 00169 adds `template_notifications.runs` (`manual`/`all`) and the table `org_run_notifications`. `notify.Outbox.RunGroupFinished` keeps backlog 2.72's single owner (`runOwner` / `chainedRunFinished`) and unions its channels with the run's own template's all-runs channels and the org run rules' channels, deduplicated in Go, queued as one `run.finished` event. The template rules endpoint gains `all_runs`; new `GET/PUT /api/v1/orgs/{org}/run-notifications`. SPA: a template **Notifications** tab (rule editor with "Applies to", read-only org rules) and a **Run rules** card on Settings → Notifications. `notifyprefs.Default` turns `{run_failed, in_app}` on.

**Tech Stack:** Go (huma, sqlc, pgx, goose), Postgres, React + TanStack Query, Vitest.

**Spec:** `docs/superpowers/specs/2026-12-07-run-failure-notifications-design.md` (owner-approved, binding). Neighbour: `docs/superpowers/plans/2026-11-30-run-notification-rules-2.72.md`.

## Global Constraints

- Migration **00169**, additive: `ALTER TABLE template_notifications ADD COLUMN runs text NOT NULL DEFAULT 'manual' CHECK (runs IN ('manual', 'all'));` and `org_run_notifications (org_id, channel_id, events)` exactly as in the spec, `PRIMARY KEY (org_id, channel_id)`, the RLS pair of `template_notifications` (00151).
- Backup fixture rows for the new column and the new table (`internal/backup/fixture_test.go`); run `go test -race -timeout 900s ./internal/backup/...`.
- Layers: handlers decode → `notify.Service` → `notify.RuleStore` (SQL in `store_sql.go`, outbox SQL in `outbox_run*.go` only).
- Tests: `go test -race -timeout 900s ./internal/<pkg>/...`; `internal/api` with `-timeout 1800s -run <names>`; never `go test ./...`, `make test` or `internal/e2e`. No exact time compares. Channels never dial out (tests only read queued deliveries).
- Every file added or changed ≥ 80 % statement coverage (Go and SPA); no new entries in `scripts/coverage/*-legacy.tsv`.
- Regenerate, never hand-edit: `PATH="$HOME/go/bin:$PATH" make sqlc`; `cd web && PATH="$PWD/node_modules/.bin:$PATH" bash scripts/api-gen.sh`.
- SPA: `npx vitest run <files>`, `npm run lint`, `npx tsc --noEmit`; English and German strings; no data fetching in `web/src/ui`.
- Before each commit: `golangci-lint run ./internal/<touched>/...` and `gofmt -s -l .` report nothing.
- Commits: Conventional Commits, footer exactly `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`. Never push.
- Public texts never name the tech stack.

## Rulings

- **R1 Union of three sources, deduplicated in Go, one event.** Order: owner, the run's template all-runs rules, org run rules; first occurrence wins. — Why: spec Goal 3; the event is built once, so every channel gets the same text. Note: the spec says `notification_deliveries` has no unique key on event and channel, but 00028 has `UNIQUE (org_id, event_key, channel_id)` and `InsertNotificationDelivery` is `ON CONFLICT DO NOTHING`; the Go dedup stays (no wasted ids, one clear place), and the key is the backstop. — Cost if wrong: none.
- **R2 The owner path is unchanged.** A manual run (and a manual-root follow-up) reads its owner template's rules whatever their `runs`; `NotifyTemplateRuleChannels` keeps no `runs` filter. — Why: spec table, row one.
- **R3 All-runs source = `r.TemplateID`** (for a follow-up, the follow-up's template), filtered `runs = 'all'`. Org source: every run with `r.TemplateID != nil`.
- **R4 Ownerless runs** (no owner: a system-started chain, an empty `path`, a missing follow-up row, a webhook run without `TriggerRef`; or the owner gone: its context read is `pgx.ErrNoRows`) read their names through `NotifyTemplateContext` with the run's template as owner template; `Schedule` and `Trigger` stay nil and `run.trigger` is `r.Trigger` (`chain` for a follow-up — a new `run.trigger` value, named in `docs/upgrades.md`). `FollowUpOf` is set when the follow-up row has a path. The run's template gone too → nothing. — Cost if wrong: one text field.
- **R5 Template rule scope lives on `ChannelRule.AllRuns bool`** (meaningful for templates only), and the service returns `TemplateRuleSet{Rules, AllRuns}`. A channel in `allRuns` that no rule names is the new sentinel `notify.ErrAllRunsWithoutRule`, mapped to **422** before `ErrInvalidInput` (400) in `mapNotifyErr`. Duplicates in `all_runs` collapse. `all_runs` is `omitempty` on input (missing = none → every row `manual`) and always present on output (`[]` when none). — Cost if wrong: one sentinel.
- **R6 Org run rules API** `GET/PUT /api/v1/orgs/{org}/run-notifications`, body `{rules:[{on, channels}]}` (`RunNotifyRulesBody`, 16 rules × 20 channels), read `channels.read`, write `channels.write`, audit `withAudit("setOrgRunNotifications", "channel")`, `setAuditObject(ctx, "", "updated the organization's run notifications")` as the run request card's PUT does.
- **R7 Owner-vs-channel foreign key in `replaceRules`:** for `org_run_notifications` the owner match is the full constraint name `org_run_notifications_org_id_fkey` (the composite channel key's name, `org_run_notifications_org_id_channel_id_fkey`, also contains `org_id`). An unknown channel stays `ErrInvalidInput`.
- **R8 The new default reaches upgraded installations.** `SeedInstallation` already wrote `{run_failed, in_app} = false` at every start since 4.44a, so changing `Default` alone changes only fresh installs. 00169 therefore also sets that installation cell on **only where it was never changed after seeding**: `enabled = false AND updated_at < (SELECT min(updated_at) FROM personal_notify_prefs WHERE layer = 'installation') + interval '1 minute'` (every write through `UpsertPersonalNotifyPref` bumps `updated_at`). An administrator's explicit installation off, and every org/user layer, still win. Push stays off. — Why: Goal 5 for the owner's own installation without overriding an explicit choice. — Cost if wrong: an administrator who switched it off within a minute of the first start sees it on (open point for the controller).
- **R9 SPA placement:** template tab `notifications` between `runs` and `settings`; the editor moves there from Settings. "Run rules" is a card on Settings → Notifications (`ChannelsPage`), after the digest card. The template tab's org list renders (and queries) only with `channels.read`. "Applies to" is a per-channel-row select (rules are stored per channel); a channel without a stored value (a new rule) is "All runs".
- **R10 Rolling upgrade:** an older manager ignores `runs` and `org_run_notifications` (it reports as before), and an older manager's template PUT writes rows without `runs`, i.e. `manual`. Stop every manager before the new one starts, as for 2.72.

## Review Focus

1. **An upgraded template rule (`runs` defaulted to `manual`) never fires for a scheduled or webhook run** — `TestUpgradedTemplateRuleStaysManual` (Task 2).
2. **One channel routed by the owner, the template's all-runs rules and the org run rules gets one delivery** — `TestRunSourcesQueueEachChannelOnce` (Task 2) and end to end `TestOrgRunRuleAndTemplateRuleShareOneDelivery` (Task 4).
3. **A dry run (check mode) tells no source** — `TestDryRunTellsNoSource` (Task 2).
4. **A follow-up uses its own template's all-runs rules, not its chain root template's** — `TestFollowUpUsesItsOwnTemplatesAllRunsRules` (Task 2).
5. **A PUT without `all_runs` (an older client) stores every row `manual`** — `TestTemplateRulesPutWithoutAllRunsKeepsManual` (Task 3).

---

### Task 1: Schema, queries, rule store and service

**Files:**
- Create: `internal/db/migrations/00169_run_failure_notifications.sql`
- Modify: `internal/db/queries/notifications.sql` (template rule queries ~305–336; append org queries), `internal/db/gen/*` (sqlc)
- Modify: `internal/notify/rules.go` (ChannelRule, RuleStore, template service methods), `internal/notify/store_sql.go:184-195, 253-263` (+ org store methods), `internal/notify/channel.go:19-26` (sentinel)
- Create: `internal/notify/org_run_rules.go` (org service methods)
- Modify: `internal/api/run_notify_rules_handlers.go` (compile only: pass `nil`, read `.Rules`), `internal/backup/fixture_test.go:85`
- Test: `internal/notify/rules_test.go`, `internal/notify/run_rules_sql_test.go` (update existing `SetTemplateRules`/`TemplateRules` calls)

**Interfaces:**
- Produces (sqlc): `ListTemplateNotificationsRow.Runs string`; `InsertTemplateNotificationParams.Runs string`; `NotifyTemplateAllRunsRuleChannels(ctx, gen.NotifyTemplateAllRunsRuleChannelsParams{OrgID, TemplateID uuid.UUID; Categories []string}) ([]uuid.UUID, error)` (`runs = 'all' AND c.enabled AND events && categories`, ordered by channel); `NotifyOrgRunRuleChannels(ctx, gen.NotifyOrgRunRuleChannelsParams{OrgID uuid.UUID; Categories []string}) ([]uuid.UUID, error)`; `ListOrgRunNotifications(ctx, orgID uuid.UUID)` (channel_id, events, channel_name, channel_kind, ordered by name); `DeleteOrgRunNotifications(ctx, orgID uuid.UUID) error`; `InsertOrgRunNotification(ctx, gen.InsertOrgRunNotificationParams{OrgID, ChannelID uuid.UUID; Events []string}) error`.
- Produces (notify):
  - `ChannelRule.AllRuns bool`
  - `var ErrAllRunsWithoutRule = errors.New("a channel set to all runs is in no rule")`
  - `type TemplateRuleSet struct { Rules []RuleView; AllRuns []uuid.UUID }`
  - `func scopeRules(merged []ChannelRule, allRuns []uuid.UUID) ([]ChannelRule, error)`
  - `func (s *Service) TemplateRules(ctx context.Context, orgID, templateID uuid.UUID) (TemplateRuleSet, error)`
  - `func (s *Service) SetTemplateRules(ctx context.Context, orgID, templateID uuid.UUID, rules []Rule, allRuns []uuid.UUID) (TemplateRuleSet, error)`
  - `RuleStore.OrgRunRules(ctx context.Context, orgID uuid.UUID) ([]ChannelRule, error)`, `RuleStore.ReplaceOrgRunRules(ctx context.Context, orgID uuid.UUID, rules []ChannelRule) error`
  - `func (s *Service) OrgRunRules(ctx context.Context, orgID uuid.UUID) ([]RuleView, error)`, `func (s *Service) SetOrgRunRules(ctx context.Context, orgID uuid.UUID, rules []Rule) ([]RuleView, error)` (RunCategories only)

- [ ] **Step 1: Write the failing tests**

`rules_test.go` (fake store gains `OrgRunRules`/`ReplaceOrgRunRules` recording into `replaced["org"]`):
```go
func TestTemplateRulesScopeAllRuns(t *testing.T) {
	// rules: failure → ch1, ch2
	set, err := svc.SetTemplateRules(ctx, org, tmpl, rules, []uuid.UUID{ch2, ch2})
	// err == nil; store.replaced["template"]: ch1 AllRuns false, ch2 AllRuns true
	_, err = svc.SetTemplateRules(ctx, org, tmpl, rules, []uuid.UUID{ch3})
	// errors.Is(err, ErrAllRunsWithoutRule); nothing replaced by this call
	_, _ = svc.SetTemplateRules(ctx, org, tmpl, rules, nil)
	// every stored row AllRuns == false
}
func TestOrgRunRulesRefuseSkipped(t *testing.T) {
	// SetOrgRunRules with {On: CategorySkipped} → errors.Is(err, ErrInvalidInput), replaced["org"] unset
	// {failure, success} on ch → views [failure, success]
}
```
`run_rules_sql_test.go`:
```go
func TestTemplateRuleScopeAndOrgRunRulesRoundTrip(t *testing.T) {
	set, err := w.svc.SetTemplateRules(scoped, w.org, tmpl, []notify.Rule{{On: failure, Channels: {chA, chB}}}, []uuid.UUID{w.chB.ID})
	// set.AllRuns == [chB]; SELECT runs FROM template_notifications: chA 'manual', chB 'all'
	views, err := w.svc.SetOrgRunRules(scoped, w.org, []notify.Rule{{On: failure, Channels: {chA}}, {On: change, Channels: {chA}}})
	// len(views) == 2, views[0].Channels[0].ID == chA; OrgRunRules reads the same
	_, err = w.svc.SetOrgRunRules(scoped, w.org, []notify.Rule{{On: failure, Channels: {uuid.Must(uuid.NewV7())}}})
	// errors.Is(err, notify.ErrInvalidInput) && !errors.Is(err, notify.ErrNotFound)   (R7)
	// SetOrgRunRules(nil) → empty views
}
```

- [ ] **Step 2: Run to verify they fail**

Run: `go test -race -timeout 900s -run 'TestTemplateRulesScopeAllRuns|TestOrgRunRulesRefuseSkipped|TestTemplateRuleScopeAndOrgRunRulesRoundTrip' ./internal/notify/...`
Expected: build failure (`SetOrgRunRules` undefined, too many arguments to `SetTemplateRules`).

- [ ] **Step 3: Migration, queries, sqlc**

00169 per Global Constraints (no index beyond the primary key; Down drops the table and the column). Template queries: `ListTemplateNotifications` selects `n.runs`; `InsertTemplateNotification` takes `@runs`. Run `PATH="$HOME/go/bin:$PATH" make sqlc`.

- [ ] **Step 4: Implement store and service**

`TemplateRules` maps rows field by field (the row no longer converts to `ListScheduleNotificationsRow`); `ReplaceTemplateRules` writes `runs` from `AllRuns`; `OrgRunRules`/`ReplaceOrgRunRules` use `replaceRules` with `ruleTable{owner: "organization", ownerColumn: "org_run_notifications_org_id_fkey", …}` (R7). `SetTemplateRules`: `mergeRules(RunCategories(), rules)` → `scopeRules` → store. Adapt the two template handlers to the new signatures (`nil`, `.Rules`) so `go build ./...` stays green.

- [ ] **Step 5: Backup fixture**

Line 85 becomes `INSERT INTO template_notifications (org_id, template_id, channel_id, events, runs) VALUES (…, '{success}', 'all');` and add `INSERT INTO org_run_notifications (org_id, channel_id, events) VALUES ('00000000-0000-4000-8000-000000000001', '00000000-0000-4000-8000-00000000040d', '{failure,change}');`.

- [ ] **Step 6: Run to verify they pass**

Run: `go build ./... && go test -race -timeout 900s ./internal/notify/... ./internal/backup/... ./internal/db/...`
Expected: PASS (incl. `TestRoundTripRestoresEveryRow`, `TestEveryOrgOwnedTableForcesRowLevelSecurity`).

- [ ] **Step 7: Commit**

`git commit -m "feat(notify): template rule scope and organization run rules"` (footer as in Global Constraints).

---

### Task 2: Outbox — union of owner, template all-runs and org rules

**Files:**
- Create: `internal/notify/outbox_run_sources.go`
- Modify: `internal/notify/outbox_run.go:52-170` (`RunGroupFinished`, `chainedRunFinished`, `queueRunFinished`)
- Test: create `internal/notify/run_sources_sql_test.go`; add `TestUnionChannelsKeepsFirstSeenOnce` to `internal/notify/rules_test.go` (package `notify`)

**Interfaces:**
- Consumes: Task 1's `NotifyTemplateAllRunsRuleChannels`, `NotifyOrgRunRuleChannels`, `Service.SetTemplateRules(…, allRuns)`, `Service.SetOrgRunRules`.
- Produces (unexported):
  - `func unionChannels(sets ...[]uuid.UUID) []uuid.UUID`
  - `func (o *Outbox) runChannels(ctx context.Context, q *gen.Queries, orgID uuid.UUID, owner *ruleOwner, runTemplate *uuid.UUID, categories []string) ([]uuid.UUID, error)`
  - `func (o *Outbox) runContext(ctx context.Context, q *gen.Queries, orgID uuid.UUID, owner *ruleOwner, runTemplate uuid.UUID, fu *followUpRef) (eventContext, *ruleOwner, error)` — returns the owner whose context was read, nil when it is gone (R4); `pgx.ErrNoRows` when the run's template is gone too.
  - `queueRunFinished(ctx, q, r jobs.RunGroupResult, owner *ruleOwner, fu *followUpRef) error` — `owner` nil means none. `EnqueueDecision`, `FollowUpDecision`, `enqueueOwned` stay as they are.

- [ ] **Step 1: Write the failing tests**

All on `newRunOwners` (schedule: failure → A, B; template: failure → C, disabled; success → C; trigger: failure → D), `scoped := db.WithOrgScope(ctx, w.org)`:
```go
func TestUnionChannelsKeepsFirstSeenOnce(t *testing.T) // unionChannels({a,b},{b,c},nil,{a}) == {a,b,c}

func TestUpgradedTemplateRuleStaysManual(t *testing.T) {
	// chE := seedChannel(t, w.d, w.org), a channel no other source names
	// raw INSERT INTO template_notifications (org_id, template_id, channel_id, events) VALUES (org, tmpl, chE, '{failure}')  — no runs column, as an upgraded row
	// scheduled failed run → channels exactly {A, B}; webhook failed run → exactly {D}; manual failed run → exactly {C, E}
}
func TestAllRunsTemplateRulesCoverEveryRun(t *testing.T) {
	// SetTemplateRules(failure → C, success → C; allRuns {C})
	// scheduled failed → {A, B, C}; webhook failed → {D, C}; manual failed → {C} once; webhook success → {C}
}
func TestRunSourcesQueueEachChannelOnce(t *testing.T) {
	// SetOrgRunRules(failure → A, C); SetTemplateRules(failure → A; allRuns {A})
	// scheduled failed run: len(queuedFor) == 3, channels {A, B, C}, each exactly once
	// every delivery's ev.Schedule.ID == w.schedule && ev.Run.Trigger == "schedule"   (owner context kept)
}
func TestOrgRunRulesCoverEveryRunWithATemplate(t *testing.T) {
	// SetOrgRunRules(failure → D, chDisabled)
	// manual, scheduled and webhook failed runs each include D, never chDisabled
	// manual success → no D; a manual run with TemplateID nil → nothing queued
}
func TestDryRunTellsNoSource(t *testing.T) {
	// org rule failure → D; template failure → C with allRuns {C}
	// CheckMode runs of manual, schedule, webhook and chain → len(w.queued(t)) == 0
}
func TestFollowUpUsesItsOwnTemplatesAllRunsRules(t *testing.T) {
	// root template (w.tmpl) rules: failure → C, allRuns {C}
	// webhook-root follow-up template F (seedFollowUp "restart-services", root webhook/w.trigger): SetTemplateRules(F, failure → B, allRuns {B})
	// follow-up fails → channels exactly {D, B}: D (root trigger, owner), B (F's all runs), not C (root template's all runs)
	// ev.Template.ID == F && ev.FollowUpOf.Name == "patch-all" && ev.Trigger.ID == w.trigger
}
func TestOwnerlessRunsReachTemplateAndOrgRules(t *testing.T) {
	// SetOrgRunRules(failure → D)
	// system-root follow-up (seedFollowUp root "system", nil ref) fails → {D};
	//   ev.Schedule == nil && ev.Trigger == nil && ev.Run.Trigger == "chain" && ev.Template.Name == the follow-up's && ev.FollowUpOf.Name == "patch-all"
	// trigger deleted, then a webhook run (TriggerRef = old id) fails → {D}; ev.Trigger == nil && ev.Run.Trigger == "webhook" && ev.Template.Name == "patch-all"
}
```
The existing 2.72 tests stay unchanged and must still pass (they have no all-runs or org rules).

- [ ] **Step 2: Run to verify they fail**

Run: `go test -race -timeout 900s -run 'TestUnionChannels|TestUpgradedTemplateRule|TestAllRunsTemplateRules|TestRunSourcesQueue|TestOrgRunRulesCover|TestDryRunTellsNoSource|TestFollowUpUsesItsOwn|TestOwnerlessRuns' ./internal/notify/...`
Expected: `unionChannels` undefined; after a stub, the SQL tests FAIL on missing C/D deliveries.

- [ ] **Step 3: Implement**

`RunGroupFinished`: check mode first (unchanged); non-chain: `owner, ok := runOwner(r)`; nothing when `!ok && r.TemplateID == nil`. `chainedRunFinished`: a missing row or a root it cannot own (today's `return nil` cases) continues with `owner = nil` (and `fu` set when `len(row.Path) > 0`) instead of returning, as long as `r.TemplateID != nil`. `queueRunFinished`: `runChannels` → nothing when empty → `runContext` → `insert`. `Run.Trigger` = owner kind with an owner, `r.Trigger` without (R4); `Schedule`/`Trigger` refs only with an owner.

- [ ] **Step 4: Run to verify they pass**

Run: `go test -race -timeout 900s ./internal/notify/...` — Expected: PASS. Check `go test -coverprofile` shows `outbox_run.go` and `outbox_run_sources.go` ≥ 80 %.

- [ ] **Step 5: Commit**

`git commit -m "feat(notify): report a run to its owner's, its template's all-runs and the organization's rules"`

---

### Task 3: Template rules API — `all_runs`

**Files:**
- Modify: `internal/api/run_notify_rules_handlers.go` (template GET/PUT), `internal/api/notify_handlers.go:280` (`mapNotifyErr`)
- Test: `internal/api/run_notify_rules_test.go`

**Interfaces:**
- Consumes: `Service.TemplateRules`, `Service.SetTemplateRules(…, allRuns)`, `notify.ErrAllRunsWithoutRule`, `notify.TemplateRuleSet`.
- Produces: `type TemplateNotifyRulesBody struct { Rules []runNotifyRuleBody \`json:"rules" maxItems:"16"\`; AllRuns []string \`json:"all_runs,omitempty" maxItems:"320" doc:"Channel ids whose rule covers every run of the template; the others cover manual runs only"\` }`; `templateNotifyRulesOutput` with `Body struct{ Rules []runNotifyRuleDTO \`json:"rules"\`; AllRuns []string \`json:"all_runs"\` }`; `func templateNotifyRulesOut(set notify.TemplateRuleSet) *templateNotifyRulesOutput` (`AllRuns` never nil). Trigger endpoints keep `RunNotifyRulesBody` / `runNotifyRulesOutput`.

- [ ] **Step 1: Write the failing tests**

```go
func TestTemplateNotificationRulesAllRuns(t *testing.T) {
	// PUT {rules: [failure → A, success → B], all_runs: [A]} → 200; body.all_runs == [A]
	// GET → all_runs == [A]
	// PUT {rules: [failure → A], all_runs: [B]} → 422
	// PUT all_runs: ["not-a-uuid"] → 400
}
func TestTemplateRulesPutWithoutAllRunsKeepsManual(t *testing.T) {
	// PUT {rules, all_runs: [A]}, then PUT {rules} (no all_runs key) → 200, body.all_runs == []
	// SELECT count(*) FROM template_notifications WHERE template_id = $1 AND runs <> 'manual' == 0
}
```
The existing `TestTemplateNotificationRules` keeps passing unchanged.

- [ ] **Step 2: Run to verify they fail**

Run: `go test -race -timeout 1800s -run 'TestTemplateNotificationRules|TestTemplateRulesPutWithoutAllRuns' ./internal/api/`
Expected: FAIL (`all_runs` missing in the response; 400 instead of 422).

- [ ] **Step 3: Implement** — decode `AllRuns` with `parseUUID(raw, "channel id")`; map `ErrAllRunsWithoutRule` → `huma.Error422UnprocessableEntity(err.Error())` ahead of `ErrInvalidInput`.

- [ ] **Step 4: Run to verify they pass** — same command, plus `-run 'TestRunNotificationRules|TestTriggerNotificationRules'`. Expected: PASS.

- [ ] **Step 5: Commit** — `git commit -m "feat(api): template notification rules can cover every run"`

---

### Task 4: Org run rules API

**Files:**
- Create: `internal/api/org_run_notify_handlers.go`, `internal/api/org_run_notify_rules_test.go`
- Modify: `internal/api/api.go:846` (register next to `registerRunNotifyRoutes`)

**Interfaces:**
- Consumes: `Service.OrgRunRules`, `Service.SetOrgRunRules`, `runNotifyRules(RunNotifyRulesBody)`, `runNotifyRulesOut([]notify.RuleView)`.
- Produces: `func registerOrgRunNotifyRoutes(hapi huma.API, deps Deps)`; `GET /api/v1/orgs/{org}/run-notifications` → `{rules:[{on, channels:[{id,name,kind}]}]}`; `PUT` same path, body `RunNotifyRulesBody`, operation id `setOrgRunNotifications` (R6).

- [ ] **Step 1: Write the failing tests**

```go
func TestOrgRunNotificationRules(t *testing.T) {
	// viewer GET → 403; operator GET → 200 {rules: []}; operator PUT → 403 (no channels.write)
	// admin PUT {rules: [failure → A]} → 200; GET → rules[0].on == "failure", channels[0].name == "ops-hook"
	// skipped → 400 or 422; unknown channel → 400; another org's channel → 400 and nothing stored
	// audit_events: one row with action 'PUT setOrgRunNotifications' for the org
	// a manual run of the template (no template rules) finished failed via f.s.Queue.Finish → deliveriesOf(A) has one run.finished
}
func TestOrgRunRuleAndTemplateRuleShareOneDelivery(t *testing.T) {
	// org rule failure → A; template PUT {rules: [failure → A], all_runs: [A]}
	// a failed manual run → deliveriesOf(A) has exactly 1 delivery
}
```

- [ ] **Step 2: Run to verify they fail**

Run: `go test -race -timeout 1800s -run 'TestOrgRunNotificationRules|TestOrgRunRuleAndTemplateRuleShareOneDelivery' ./internal/api/` — Expected: FAIL with 404.

- [ ] **Step 3: Implement** the two handlers per R6 (`requireOrg(ctx, deps, in.Org, tenancy.PermChannelsRead|PermChannelsWrite)`, `mapNotifyErr`).

- [ ] **Step 4: Run to verify they pass** — same command. Expected: PASS.

- [ ] **Step 5: Commit** — `git commit -m "feat(api): organization run notification rules"`

---

### Task 5: Personal "Run failed" on by default, upgrade notes

**Files:**
- Modify: `internal/notifyprefs/matrix.go:109-122` (`Default` and its comment), `internal/db/migrations/00169_run_failure_notifications.sql` (append the R8 UPDATE), `docs/upgrades.md` (Migrations section after the 00168 entry, and "Behaviour changes to check after an upgrade")
- Create: `internal/db/run_failed_default_migration_test.go`
- Test: `internal/notifyprefs/resolve_test.go:107` (`TestDefaultsAreTheSpecs`), `internal/personalnotify/notifier_sql_test.go:288` (`TestQueuedNoticesFanOut`), `internal/api/notify_defaults_routes_test.go:214` (`TestInstallationNotificationDefaultsRoutes`)

**Interfaces:**
- Produces: `Default(Cell{EventRunFailed, KindInApp}) == true`, `Default(Cell{EventRunFailed, KindPush}) == false`, e-mail false; others unchanged.

- [ ] **Step 1: Write the failing tests**

```go
// TestDefaultsAreTheSpecs: want := k != KindEmail && (e is run_request_waiting, device_waiting or alert_critical) || (e == EventRunFailed && k == KindInApp)

// TestQueuedNoticesFanOut: the viewer's user_org run_failed is set OFF (was ON);
// want {w.viewer, EventRunFailed, 0} (explicit off wins) and {w.operator, EventRunFailed, 1} (built-in default on)

// TestInstallationNotificationDefaultsRoutes: run_failed/in_app reads "on"; the later PUT stores "off" and reads it back "off"

func TestRunFailedDefaultMigration(t *testing.T) {
	// two fresh databases (testdb.FreshDatabase), each MigrateTo(ctx, 168), then rows at layer 'installation':
	//   alert_critical/in_app true @ T; run_failed/in_app false @ T+1s; run_failed/push false @ T
	// "seeded": Migrate → run_failed/in_app enabled == true, run_failed/push == false
	// "changed by an administrator": run_failed/in_app updated_at = T + 1 day → stays false after Migrate
}
```
`TestPushColumnOnTheDefaultsPages` stays as is (pins push off).

- [ ] **Step 2: Run to verify they fail**

Run: `go test -race -timeout 900s -run 'TestDefaultsAreTheSpecs|TestQueuedNoticesFanOut|TestRunFailedDefaultMigration' ./internal/notifyprefs/... ./internal/personalnotify/... ./internal/db/...` — Expected: FAIL.

- [ ] **Step 3: Implement** the `Default` case and the 00169 UPDATE (R8; Down leaves the cell as it is, commented).

- [ ] **Step 4: Upgrade notes** — Migrations: 00169 (column default `manual` so nothing gets noisier, the new table, the R8 cell flip and its condition), API additions (`all_runs`, `/run-notifications`, `run.trigger` may read `chain`), skew per R10, the backup carries both. Behaviour changes: "Members who may read runs get the in-app 'Run failed' notice by default (backlog 2.157, migration 00169)", what turns it off.

- [ ] **Step 5: Run to verify they pass** — the Step 2 command, plus `go test -race -timeout 1800s -run 'TestInstallationNotificationDefaultsRoutes|TestNotificationDefaultsRoutes|TestPushColumnOnTheDefaultsPages' ./internal/api/`. Expected: PASS.

- [ ] **Step 6: Commit** — `git commit -m "feat(notifyprefs): run failed in app on by default"`

---

### Task 6: SPA — template Notifications tab with "Applies to"

**Files:**
- Regenerate: `web/src/api/schema.d.ts`
- Modify: `web/src/api/hooks/useNotifications.ts:154-172`, `web/src/features/notifications/NotifyRuleEditor.tsx`, `web/src/features/templates/{TemplateNotifications.tsx,templateTabs.ts,TemplateDetailPage.tsx,TemplateSettingsTab.tsx}`, `web/src/i18n/{en,de}/templates.ts`
- Create: `web/src/features/templates/TemplateNotificationsTab.tsx`, `web/src/features/notifications/OrgRunRulesList.tsx`, `web/src/features/templates/TemplateNotificationsTab.test.tsx`
- Test: `web/src/features/notifications/RunNotifications.test.tsx`, `web/src/features/templates/templateTabs.test.ts`

**Interfaces:**
- Consumes: Task 3's `{rules, all_runs}`; Task 4's `GET /api/v1/orgs/{org}/run-notifications`.
- Produces:
  - `export type TemplateNotifyInput = { rules: RunNotifyRuleInput[]; all_runs: string[] }`; `useSetTemplateNotifications(org, templateId)` → `mutationFn(body: TemplateNotifyInput)`
  - `useOrgRunNotifications(org: string, enabled = true)`, query key `['org-run-notifications', org]`
  - `NotifyRuleEditor` prop `rowChoice?: RowChoice`, rendered per channel row as the project's `ui/Select` (native `<select>` is lint-banned) with `aria-label` `${channel name} ${rowChoice.label}`, `export interface RowChoice { label: string; options: readonly { value: string; label: string }[]; stored: Record<string, string>; fallback: string }`; `onSave: (rules: RuleInput<C>[], choices: Record<string, string>) => Promise<unknown>` — `choices` holds only channels in some rule
  - `TEMPLATE_TABS = ['overview', 'variables', 'schedules', 'triggers', 'runs', 'notifications', 'settings']`
  - `TemplateNotificationsTab({ org, template, role }: { org: string; template: Template; role: string })`; `OrgRunRulesList({ org }: { org: string })`
- Copy (en): tab `Notifications`; title `Notifications for this template's runs`; none `No notifications — runs of this template appear in the activity feed only.`; hint `Each rule covers all runs of this template or only the runs started by hand or by an approved run request, retries included. A retry's follow-ups keep the notifications of the run it retries. Dry runs notify nobody.`; `Applies to`, `All runs`, `Manual runs only`; on top `Schedules and webhook triggers have their own notifications on top.`; org list title `Also applies: organization run rules`, none `No organization run rules. Administrators add them under Settings → Notifications.`, link `Organization run rules`. Keys move from `templates.page.settings.notifications` to `templates.page.notifications`; German mirrors.

- [ ] **Step 1: Write the failing tests**

```tsx
// RunNotifications.test.tsx — TemplateNotifications
it('sends all_runs for rows set to All runs; a new rule starts on All runs', async () => {
  // GET tp1 → { rules: [{ on: 'failure', channels: [c1] }], all_runs: [] }
  expect(await screen.findByRole('combobox', { name: 'ops hook Applies to' })).toHaveValue('Manual runs only');
  // click 'ops mail on success'; combobox 'ops mail Applies to' shows 'All runs'; Save
  await waitFor(() => expect(put).toEqual({ rules: [{ on: 'failure', channels: ['c1'] }, { on: 'success', channels: ['c2'] }], all_runs: ['c2'] }));
});
it('shows each channel’s scope to readers', ...) // canWrite={false}, all_runs ['c1'] → text '→ ops hook (All runs)'
// the existing TriggerNotifications test still expects put toEqual { rules: [...] } exactly (no choices leak)

// TemplateNotificationsTab.test.tsx
it('lists the organization run rules read-only with a link', ...)  // role admin; GET run-notifications → failure → ops hook; text 'Also applies: organization run rules', link 'Organization run rules' href '/o/acme/settings/notifications', no checkbox in that list
it('says where to add organization run rules when there are none', ...)
it('leaves the organization list out without channels.read', ...)  // role viewer: no request to /run-notifications (mockApi records), no 'Also applies' text

// templateTabs.test.ts: { raw: 'notifications', want: 'notifications' }; TEMPLATE_TABS.indexOf('notifications') === TEMPLATE_TABS.indexOf('runs') + 1
```

- [ ] **Step 2: Run to verify they fail**

Run: `cd web && npx vitest run src/features/notifications/RunNotifications.test.tsx src/features/templates/TemplateNotificationsTab.test.tsx src/features/templates/templateTabs.test.ts` — Expected: FAIL.

- [ ] **Step 3: Implement** — regenerate the client; the tab renders `TemplateNotifications` (canWrite = `may(role, 'templates.write') && may(role, 'channels.read')`), the on-top line, and `OrgRunRulesList` only when `may(role, 'channels.read')`; Settings tab drops the editor and its doc paragraph; `TemplateDetailPage` adds the item and panel.

- [ ] **Step 4: Run to verify they pass** — Step 2 command plus `npx vitest run src/features/templates`, `npm run lint`, `npx tsc --noEmit`. Expected: PASS, no findings.

- [ ] **Step 5: Commit** — `git commit -m "feat(web): template notifications tab with a scope per rule"`

---

### Task 7: SPA — organization Run rules card

**Files:**
- Create: `web/src/features/notifications/RunRulesCard.tsx`, `web/src/features/notifications/RunRulesCard.test.tsx`
- Modify: `web/src/features/notifications/ChannelsPage.tsx:113-115`, `web/src/api/hooks/useNotifications.ts`, `web/src/i18n/{en,de}/notifications.ts`

**Interfaces:**
- Consumes: `useOrgRunNotifications` (Task 6), `NotifyRuleEditor`, `RUN_CATEGORIES`.
- Produces: `useSetOrgRunNotifications(org: string)` → `mutationFn(rules: RunNotifyRuleInput[])`, invalidates `['org-run-notifications', org]`; `RunRulesCard({ org, canWrite }: { org: string; canWrite: boolean })`; i18n `notifications.runRules = { title: 'Run rules', none: 'No run rules — runs notify through their template, schedule and trigger notifications only.', hint: 'These rules apply to every run in this organization, in addition to template, schedule and trigger notifications. Each channel gets one message per run.' }`.

- [ ] **Step 1: Write the failing test**

```tsx
it('an administrator edits the organization run rules', ...) // canWrite; click 'ops hook on failure'; Save → put toEqual { rules: [{ on: 'failure', channels: ['c1'] }] }; no 'skipped / missed' checkbox
it('readers see the rules as text', ...) // canWrite={false} → '→ ops hook', no Save button
```

- [ ] **Step 2: Run to verify it fails** — `cd web && npx vitest run src/features/notifications/RunRulesCard.test.tsx`. Expected: FAIL (module missing).

- [ ] **Step 3: Implement** the card (a `max-w-[880px]` block after `DigestCard`, `canWrite` = `channels.write`).

- [ ] **Step 4: Run to verify it passes** — plus `npx vitest run src/features/notifications`, `npm run lint`, `npx tsc --noEmit`. Expected: PASS.

- [ ] **Step 5: Commit** — `git commit -m "feat(web): organization run rules on the notifications page"`

---

### Task 8: Backlog

**Files:** `docs/BACKLOG.md` (after row 2.156)

- [ ] **Step 1:** Add row `| 2.157 | Run failure notifications: template rules for every run, org run rules | done | …`: date 2026-12-07, branch `feat/2.157-run-failure-notifications`, spec and plan paths, one paragraph (the three sources and dedup, `runs` default `manual`, migration 00169, `all_runs`, `/run-notifications`, the template tab and the Run rules card, the in-app default and the seeded-cell flip of R8), left out (installation-wide rules → 2.158, filters on org rules, system jobs), ending `User docs: pending`.
- [ ] **Step 2:** Add row `| 2.158 | Installation-wide run rules | idea | Out of scope of 2.157: channels belong to an organization (\`notification_channels.org_id\`), so installation-wide run rules first need installation-wide channels. |`.
- [ ] **Step 3:** `git commit -m "docs: backlog 2.157 done"`
