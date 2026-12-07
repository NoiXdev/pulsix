# Run failure notifications: template rules for every run, org run rules (backlog 2.157)

Status: draft, 2026-12-07. Builder check done; the calls it raised are marked "controller's call".

## Intent

The owner had cron and webhook runs fail without hearing about it, and wants to be told. Quote: "einige cron bzw webhook job sind gefailt und da würde ich gern eine Info drüber haben".

The owner asked for two things:
- a notifications tab on job templates, where you can set that a failed run notifies you;
- org-wide rules, so the whole thing can be set up cleanly.

### Why nobody was told today

Each finished run group is reported under exactly **one** owner's rules (backlog 2.72, `internal/notify/outbox_run.go`, `runOwner`):

| Run | Rules used today |
|---|---|
| scheduled | the schedule's |
| webhook | the trigger's |
| manual (a retry too) | the template's |
| follow-up | its chain root's owner |

So a template's rules never cover its cron or webhook runs. A schedule or trigger without rules reports nothing.

The personal in-app notice "Run failed" (`notifyprefs.EventRunFailed`) also exists, but it is **off** by default: `notifyprefs.Default` returns false for it.

## Goals

1. A template's rules can cover **every** run of that template: manual, scheduled, webhook and follow-up.
2. An organization can set **org run rules** that apply to every run in the org, for example "every failed run to #ops".
3. **Rules add up, and each channel is told once.** A run is reported to the union of:
   - its owner's rules (as today);
   - its template's all-runs rules;
   - the org run rules.

   Each channel gets at most one message per run.
4. Templates get their own **Notifications** tab. It shows the template's rules and, read-only, the org run rules that also apply.
5. The personal in-app "Run failed" notice is **on by default** for members who may read runs.

## Non-goals

- **No installation-wide run rules.** Channels belong to an organization (`notification_channels.org_id`), so installation-wide rules would first need installation-wide channels. Recorded as backlog idea 2.158.
- **No filters on org run rules** by template, trigger kind or host. An org rule covers every run in the org. Use template rules for anything narrower.
- **No change to schedule and trigger rules** or to their semantics.
- **No new event kinds and no new message shape.** The run.finished event and its text stay as they are.
- **No notifications for system jobs** and webhook repository syncs (runs without a template). They stay silent, as today.

## Anti-goals

- **An existing setup must not get noisier without anyone acting.** A template rule set up for manual runs (for example "success → #deploys") must not start firing on every cron run after the upgrade.
- **A channel must never get two messages for one run** because two sources route it.

## Approaches considered

1. **Add sources, don't replace them (chosen).**
   - The owner's rules stay.
   - Template rules gain a per-rule scope, "manual runs" or "all runs".
   - A new org run rules table is added.
   - The outbox unions the channels.

   Small, additive, keeps every existing configuration meaning what it meant.
2. **Org rules with a template filter only.** One place to configure, but nothing to set on the template itself, against the owner's wish for a tab there.
3. **A separate "monitoring rules" concept next to the existing rules.** It duplicates rule sets and makes "which rule fired?" harder to answer.

The owner handed the how to the controller ("weiter"). Option 1 is the controller's pick.

## Design

### Data (migration 00169, additive)

**Template rule scope:**
```sql
ALTER TABLE template_notifications ADD COLUMN runs text NOT NULL DEFAULT 'manual' CHECK (runs IN ('manual', 'all'));
```
- Existing rows become `manual`, which is today's meaning.
- The scope is per rule, so per channel: one channel can hear about every run while another only hears about manual ones.

**Org run rules:**
```sql
CREATE TABLE org_run_notifications (
  org_id     uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  channel_id uuid NOT NULL,
  events     text[] NOT NULL CHECK (cardinality(events) > 0 AND events <@ ARRAY['failure', 'change', 'success']),
  PRIMARY KEY (org_id, channel_id),
  FOREIGN KEY (org_id, channel_id) REFERENCES notification_channels (org_id, id) ON DELETE CASCADE
);
```
- It has the same RLS policies as `template_notifications`.
- It is the same merged shape: one row per channel, listing every category that channel is told about.
- It needs a backup round-trip fixture row, and the new column needs one too.

### Who is told (outbox)

A finished run group is reported to the **union** of channels from three sources. Each source picks the channels whose rule lists one of the run's categories:

| Source | Applies to |
|---|---|
| The owner's rules (`runOwner` / `chainedRunFinished`) | unchanged; a manual run's template rules count here whatever their scope |
| Template all-runs rules (`runs = 'all'`) of the run's own template | every run with a template; for a follow-up, the follow-up's own template, not the chain root's |
| Org run rules | every run with a template |

Unchanged:
- A dry run (check mode) tells nobody.
- A run without a template uses only the owner path, as today.

**Duplicates.** The channel IDs are deduplicated and the one event is queued once for that set, so each channel gets one message for the run. A run whose owner is gone still gets the other two sources.

**Event content.**
- With an owner, the event stays as it is today: trigger kind, schedule or trigger name, template, follow-up-of.
- Without one (the owner is gone, or a follow-up of a chain the system started), the names come from the template, as the template owner's context does today. `run.trigger` is then the run's own trigger kind, and no schedule or trigger ref is sent (controller's call).
- A follow-up of a chain the system started is silent today. It now reaches org rules and its template's all-runs rules, like every other run with a template (controller's call).

### API

The rule endpoints today carry rules keyed by category: `{rules: [{on: "failure", channels: [ids]}]}` (`internal/api/run_notify_rules_handlers.go`, `NotifyRuleEditor`'s `StoredRules`/`RuleInput`). That shape stays.

**Template rules.** `GET/PUT /api/v1/orgs/{org}/job-templates/{id}/notifications`:
- The body gains a top-level `all_runs: [channel ids]` (controller's call): the channels whose rows are `runs = 'all'`.
- A channel in `all_runs` must appear in at least one rule, else 422.
- On PUT, a missing `all_runs` means none, so every row is `manual` and older API clients keep today's meaning.
- Permissions are unchanged.

**Org run rules.** New endpoints `GET/PUT /api/v1/orgs/{org}/run-notifications`:
- Same `{rules: [{on, channels}]}` shape as the trigger endpoint, replace-all on PUT (controller's call).
- Reading needs `channels.read`. Writing needs `channels.write`, which is what alert routes need.
- PUT writes an audit entry like the existing rule PUTs.

### SPA

**Template page tab.** A new tab **Notifications** (`notifications`), placed between Runs and Settings:
- It takes over `TemplateNotifications` from the Settings tab.
- Each rule row gets an "Applies to" choice: "All runs" or "Manual runs only".
- A new rule starts on "All runs", and the SPA always sends `runs`.
- Below the editor is a read-only list, "Also applies: organization run rules", with each channel and its categories and a link to the org page. If there are none, it shows a line saying where to add them.
- A hint line: schedules and webhook triggers have their own rules on top.

**Org notifications area.** A new card or page **Run rules** in the org's notifications area:
- It reuses `NotifyRuleEditor` with `RUN_CATEGORIES`.
- Its hint says the rules apply to every run in the organization, in addition to template, schedule and trigger rules.

**`NotifyRuleEditor`.** It gets an optional per-rule extra control, used only by the template tab. Other callers don't change.

**Copy.** English and German strings via the existing i18n files.

### Personal default

`notifyprefs.Default` returns true for `{EventRunFailed, KindInApp}`. Push for it stays off by default (controller's call); today push follows in-app, so `Default` gets a case for this kind.
- Members without `jobs.read` still never get it (`Event.Permission`).
- An explicit off at any layer (installation, org, user, user_org, user_group) still wins.
- Email for it stays off.
- What queues the notice does not change: every failed run, system jobs included (`personalnotify.Queue.RunGroupFinished`), as for members who switched it on before (controller's call).
- `docs/upgrades.md` notes the changed default.

## Constraints

- Migrations are additive only.
- The new table needs a backup fixture.
- Coverage: every file added or changed must reach ≥ 80 %. Global coverage must not drop.
- Layering: handlers do no SQL; the rules store sits behind the notify package's interfaces, following the trigger and template rule code.
- Public docs never name the tech stack.

## Left to the builder

- Dedup happens in Go before the insert (`notification_deliveries` also has `UNIQUE (org_id, event_key, channel_id)` with `ON CONFLICT DO NOTHING` as a backstop).
- Template readers without `channels.read` do not see the org run rules list.
- The exact SQL for the union: one query, or three reads merged in Go.
- The exact place of the org "Run rules" UI in the notifications area: a card on an existing page, or its own sub-page next to alert routes.
- The audit action names.
- The test layout. The outbox tests must pin:
  - union and dedup;
  - the scope of manual versus all-runs rules;
  - follow-ups using their own template's all-runs rules;
  - check mode staying silent;
  - an existing `manual` rule not firing for a scheduled run.

## User docs

The pages to update:
- the template notifications page (the new tab, "Applies to");
- the organization notifications page (run rules);
- the personal notifications page (the new default).
