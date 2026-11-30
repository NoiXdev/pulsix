# Personal notifications, plan 1: matrix, resolution, settings and the bell (backlog 4.44a, 1.12a) — implementation plan

**Goal:** plan 1 of the approved spec `docs/superpowers/specs/2026-11-30-personal-notifications-design.md`: the personal notification matrix (events × delivery kinds) with its five layers, one resolver, the person's settings page under the account pages, and the in-app delivery kind — the bell in the shell (backlog 1.12a). E-mail (plan 2), browser push (plan 3) and the org/installation defaults UI (plan 4) are out; their storage and resolution are in.

**Architecture:** two new domain packages.
- `internal/notifyprefs` owns the matrix model (events, kinds, layers), the stored cells (`personal_notify_prefs`), the pure resolver (`Prefs.Effective`) and the settings service (the person's document, one-cell writes, org and installation default writers for plan 4).
- `internal/personalnotify` owns delivery: a per-manager notifier ticking every 15 s that, per organization, in one transaction under an advisory lock, (a) walks `alert_events` with its own ledger (the route follower's anti-join shape, `alerts.Mute` as the mute gate), (b) consumes a small queue the other sources append to, (c) fans each notice out to the members whose role allows the event and whose resolved in-app cell is on, (d) writes in-app items with burst folding and records who was told about an alert. The inbox service reads, counts and marks items; a reaper keeps 30 days.
- Sources hook where the existing notifiers already observe: `requestnotify` (announce), `devicenotify` (announce, 3.137b batching), and a `jobs.RunGroupSink` beside the outbox (run failed).
- REST under `/api/v1/auth/me/…` (interactive session); SPA: a bell component in `features/inbox` passed into `AppShell` through a slot, and `/account/notifications`.

**Spec:** `docs/superpowers/specs/2026-11-30-personal-notifications-design.md` (rows, columns, layers, defaults, behaviour, anti-goals binding). Neighbours: 2.117 (`2026-11-28-notify-approvers-2.117.md`), 3.137b (`2026-11-30-rollout-links-3.137b.md`), the v0.4b follower (`internal/alertroutes/follow.go`), 2.148 (tab poll), 4.1/3.19 (group membership and cache).

## Global Constraints
- Layers per `CLAUDE.md`; services depend on interfaces declared beside them; clock injected; no package state.
- Migrations from 00156, additive; a backup fixture row for each new table; RLS pair on every table with `org_id`.
- Tests: `go test -race -timeout 900s ./internal/{notifyprefs,personalnotify,requestnotify,devicenotify,backup,db}/...`, `./internal/api/...` with `-timeout 1800s -run`; never `go test ./...`, `make test`, `internal/e2e`. No exact time compares.
- sqlc via `PATH="$HOME/go/bin:$PATH" make sqlc`; the SPA client via `scripts/api-gen.sh`. SPA: EN/DE, no data fetching in `web/src/ui`.

## Rulings
- **R1 Two packages, `notifyprefs` and `personalnotify`.** — Why: plans 2 and 3 reuse the matrix and resolver without the inbox; the notifier needs the resolver, not the reverse. — Cost if wrong: a package merge.
- **R2 One preference table `personal_notify_prefs` keyed by layer** (`installation`, `org`, `user`, `user_org`, `user_group`; nullable `org_id`, `user_id`, `group_id` held to the layer by CHECKs; unique cell key `NULLS NOT DISTINCT`). A cell is a row with `enabled`; *inherit* is the absence of a row. The installation layer is seeded complete (7 events × 3 kinds) from the spec's defaults: in app and push on for run requests, devices and critical alerts, everything else off, e-mail all off. The seed runs at manager start (`notifyprefs.SeedInstallation`, `ON CONFLICT DO NOTHING`), not in the migration: a restore migrates the wiped schema and then copies the backup's rows, which hold the seed already, so migration-seeded rows would collide (found by the backup round trip). A cell without an installation row resolves to the same built-in default. — Why: the spec's "one table keyed by layer"; a complete base layer makes "where it came from" always answerable. — Cost if wrong: one table split.
- **R3 Ownership and RLS.** Every table with `org_id` carries the standard org pair. Person-layer and installation rows have no `org_id`, so the pair hides them from every org scope; they are reached only by queries keyed by the session's user id (the `user_preferences` model — no route takes another person's id). Person×org and person×group rows reference `org_memberships (org_id, user_id)` and items, told rows likewise, `ON DELETE CASCADE`: leaving an organization drops them. Org defaults are org-scoped rows; plan 4's route will require membership. — Cost if wrong: a policy per table.
- **R4 E-mail and push columns are hidden, not shown disabled.** The API reports each kind with `available`; only `in_app` is available in this plan, and a PUT of an unavailable kind is a 422. — Why: a disabled "coming" column promises a release nobody set, and the spec already hides an unusable column (`PULSIX_PUSH=off`). — Cost if wrong: render the flag.
- **R5 Layer order:** person×group → person×org → person → org default → installation → off. The "All organizations" scope's effective value is person → installation (org defaults differ per organization; each org scope shows them). — Cost if wrong: one label.
- **R6 Person×group:** only alert rows (critical, warning, unknown, resolved). Among the host's monitoring groups (`checks.Service.GroupsForHost`, 4.1 membership through the 3.19 cache, memoized per tick) **where the person set the cell**, the highest priority wins; equal top priority with differing values → on ("ties go to notify"). A group the person said nothing about is silent and falls through. A cluster alert uses its standalone node's host, else has no group layer. — Cost if wrong: a resolver branch.
- **R7 Alerts are read from `alert_events` by a personal pass with its own ledger** (`personal_notify_alert_state`: done, held, expired), not inside the route follower: the follower records `unrouted` before asking about mutes and never revisits it, so in an organization without routes a mute's end could never be caught up. The mute gate is `alerts.Mute` over `alerts.SQLStore` (snooze, silence, maintenance, group silences 4.13, vantage mutes 3.77), the follower's own source. — Cost if wrong: duplicate read of alert events per tick.
- **R8 Lookback, not history.** `alert_events` gains `recorded_at` (NULL for existing rows, `DEFAULT now()` for new ones); the pass reads events recorded in the last 24 h. — Why: `at` is the state's own `since` and can be far in the past, so it cannot bound the scan; without a bound the first tick would announce the whole history. The bound also keeps the anti-join cheap and lets the reaper prune the ledger. — Cost if wrong: events written during a manager outage longer than a day are not announced personally.
- **R9 Alert semantics.** `opened`, `severity_raised` and `unsnoozed` are announcements: skipped (done) when the alert is closed or acknowledged at processing time; held while muted and announced when the mute lifts with the alert still open ("as if it had just opened"); the row is the alert's live severity (crit, warn, unknown). One item per alert per tick. `closed` goes as *resolved* only to persons in `personal_notify_alert_told`, also when the alert is acknowledged or muted (2.147's owner principle: whoever was told hears the all-clear); the told rows go with it. Other event kinds are done. — Cost if wrong: one rule.
- **R10 The other events go through `personal_notify_queue`**, appended by their sources and consumed (`DELETE … RETURNING`) in the notifier's org transaction. Run requests: `requestnotify` announces personally before it reads the channel setting (one request read more per request in an organization without channels, relaxing 2.117 R16 for that read). Devices: `devicenotify.announce`, in its transaction under a savepoint, failures logged — personal device items inherit 3.137b's batching (at once, then at most every 15 min). Run failed: a `jobs.RunGroupSink` in the finishing transaction under a savepoint, for status failed or error, any trigger, never a dry run. — Cost if wrong: a source moves.
- **R11 Permissions when sending and when reading.** Fan-out takes active members whose role (or, for `devices.approve`, extra) allows the event's permission; listing and counting hide items whose event the person's current role no longer allows. — Cost if wrong: none to stored data.
- **R12 Bursts per (person, organization, event):** an unread summary updated within the last 60 s absorbs new items; otherwise, when the unread single items of the last 60 s plus the new ones reach 3, a summary is created and they move under it. The list shows a summary's newest 20 children inline. — Cost if wrong: two constants.
- **R13 Read semantics.** Opening an item marks it (a summary with its children) read; "Mark all read" marks the current organization's items. The count is unread top-level items in the current organization; other organizations with unread items are listed by name beside the bell (the marker). — Cost if wrong: one query.
- **R14 Polling.** One new cheap route, `GET /auth/me/notifications/unread?org=`, at the 2.148 cadence (30 s; react-query pauses it in background tabs), two small indexed queries; the list is read only while the bell is open. The 2.148 polls carry organization data only, nothing per person, so there was none to reuse. — Cost if wrong: one more request per 30 s per tab.
- **R15 Retention by a reaper** (advisory key 8320, hourly): items whose last activity is older than 30 days (children cascade), ledger rows older than two days, told rows older than 30 days of closed alerts, queue rows older than a day. — Cost if wrong: a constant.
- **R16 Cadence:** the notifier ticks every 15 s on every manager; each org's pass is one transaction under `pg_try_advisory_xact_lock` (the follower's pattern), so several managers are safe. — Cost if wrong: latency.
- **R17 Settings API:** interactive session only, one cell per PUT (`on`, `off`, `inherit`), returns the whole document, not audited (3.105, like appearance). — Cost if wrong: an audit wrapper.
- **R18 Content:** event, a structured subject (host or cluster name, check key and item, severity; request kind and template name; device count) and an organization-relative link. Never values, details, reasons, output. Texts are rendered in the SPA (EN/DE). — Cost if wrong: a field.
- **R19 The bell lives only in the organization shell;** the account area's dead button goes. A decided run request leaves its item as it is (no matrix row for it). — Cost if wrong: one slot.

## Review Focus
- No history flood after the upgrade (`TestPassIgnoresEventsRecordedBeforeTheUpgrade`, SQL).
- Muted alerts never notify; the mute's end announces (`TestPassHoldsAMutedAlertAndAnnouncesItWhenTheMuteEnds`, SQL; `TestDecide…`, unit).
- Acknowledged: nothing further except the resolve; resolve only to the told (`TestResolvedGoesOnlyToTheTold`, `TestAcknowledgedAlertGetsOnlyTheResolve`).
- Layer precedence and the group tie (`TestEffective` table, unit).
- Permission at sending and reading (`TestFanOutSkipsMembersWithoutThePermission`, `TestListHidesItemsTheRoleNoLongerAllows`).
- Bursts fold into one summary with children (`TestBurstFoldsIntoOneSummary`, SQL).
- RLS and ownership: another person and another org see nothing (`TestSQLPrefsAreThePersonsOwn`, API `TestNotificationRoutesAreThePersonsOwn`).
- Seeded defaults (`TestSQLSeedKeepsStoredDefaults`).

## Task 1: schema
**Files:** `internal/db/migrations/00156_personal_notifications.sql`, `internal/db/queries/personal_notify.sql`, sqlc output, `internal/backup/fixture_test.go`, `internal/db/personal_notify_migration_test.go`.
- Tables `personal_notify_prefs`, `personal_notify_items`, `personal_notify_alert_state`, `personal_notify_alert_told`, `personal_notify_queue`; `alert_events.recorded_at` + index.
- Commit `feat(db): personal notification preferences, items and ledger`.

## Task 2: notifyprefs
**Files:** `internal/notifyprefs/{matrix.go,resolve.go,service.go,store_sql.go}` + tests.
- `Event`, `Kind`, `Layer`, `Cell{Event, Kind}`, `Catalogue()`, `Event.Permission()`, `Event.AlertRow()`; `Prefs` (loaded rows) with `Effective(user, org uuid.UUID, groups []GroupRef, c Cell) (bool, Source)`; `Service.Document(ctx, user, orgs)`, `Service.SetCell(ctx, user, Scope, Cell, Value)`, `SetOrgDefault`, `SetInstallationDefault`; `Store.Load(ctx, q, org, users)`.
- Commit `feat(notifyprefs): the personal notification matrix and its resolution`.

## Task 3: inbox
**Files:** `internal/personalnotify/{inbox.go,inbox_sql.go,burst.go,reaper.go}` + tests.
- `Inbox.List(ctx, user, org, allowed)`, `Unread`, `MarkRead`, `MarkAllRead`; `writeItems(ctx, tx, …)` with burst folding; `Reaper.Sweep`.
- Commit `feat(personalnotify): in-app items, bursts and retention`.

## Task 4: notifier
**Files:** `internal/personalnotify/{notice.go,decide.go,fanout.go,notifier.go,store_sql.go,queue.go}` + tests.
- `Notice`, `decide(ev, alert, muted) verdict` (pure), `fanOut(notices, members, prefs, groups) []delivery` (pure), `Notifier.Tick/Run`, `Queue.Enqueue/EnqueueTx`, `RunFailedSink`.
- Commit `feat(personalnotify): announce alerts, requests, devices and failed runs in app`.

## Task 5: sources
**Files:** `internal/requestnotify/notifier.go`, `internal/devicenotify/notifier.go` (+ tests), `internal/app/app.go`.
- `SetPersonal(PersonalQueue)` on both notifiers; sink appended to `jobs.RunGroupSinks`; notifier and reaper started and stopped with the app.
- Commit `feat(personalnotify): wire the sources and the loops`.

## Task 6: API
**Files:** `internal/api/{personal_notify_handlers.go,personal_notify_routes_test.go}`, `internal/api/api.go`, `internal/api/apitest/apitest.go`.
- `GET/PUT /api/v1/auth/me/notification-settings`, `GET /api/v1/auth/me/notifications?org=`, `GET …/notifications/unread?org=`, `POST …/notifications/{id}/read`, `POST …/notifications/read-all?org=`.
- Commit `feat(api): personal notification settings and the in-app list`.

## Task 7: SPA
**Files:** `web/src/api/schema.d.ts` (generated), `web/src/api/hooks/usePersonalNotifications.ts`, `web/src/features/inbox/{NotificationBell.tsx,itemText.ts}`, `web/src/features/account/NotificationsPage.tsx`, `web/src/ui/shell.tsx` (bell slot), `web/src/ui/shell-nav.tsx` (account entry), `web/src/routes/OrgLayout.tsx`, `web/src/router.tsx`, i18n EN/DE, Vitest.
- Commit `feat(web): the notification bell and personal notification settings`.

## Task 8: docs
- Backlog 4.44a done, 1.12a done (pointer), 4.44 note; `docs/upgrades.md` (00156, `recorded_at`, defaults, skew). Commit `docs: backlog 4.44a done`.

## Notes from the build
- **R2 amended:** the seed moved from the migration to manager start after the backup round trip failed on it (see R2).
- **R10 detail:** 3.137b's batching (at once, then at most every 15 min) applies while an announcement period is open, which needs a device channel setting; without one every device scan with new devices (at most every 10 s) queues one personal notice, and R12's burst summary folds them.
- **R20 (new) The bell's list carries the counts too,** so opening it refreshes the badge without a second request; the unread route is the only poll.
- **R16 amended:** held announcements are re-checked against their mutes at most once a minute per organization and manager (`HeldInterval`, the route follower's cadence), not every 15 s tick, so a maintenance window holding many alerts costs no more alert and window reads than the follower's own catch-up. A mute's end is announced within about a minute.
- `ui/segmented.tsx` gained an optional `accessibleLabel`, so the per-row on/off/inherit groups have distinct accessible names while the visible legend stays the kind ("In app").
- `api.Document`'s stub deps name the two new services, or the generated client would miss the routes.

## Fix round 1 (review of 2026-11-30)
- **R21 (F1) An acknowledgement silences only while it covers the severity** (`alerts.AckCovers`: severity ≤ acknowledged_severity, now the one check the escalation pass uses too). A rise past it voids it (acknowledged_severity cleared, acknowledged_at kept) and is announced; a rise past it while muted is held. Pinned by `TestDecide`, `TestARisePastTheAcknowledgementAnnounces`, `TestAcknowledgedAlertGetsOnlyTheResolve`, `TestAckCovers`.
- **R22 (F2) The tick scans from a cursor, fairly.** `personal_notify_cursor` holds the database time the last complete tick's scan started; the scan reads alert events recorded after it less `CursorMargin` (5 min, for late commits), through `alert_events_recorded_idx (recorded_at)`. Candidates have no limit across organizations; each pass bounds itself (500). An organization whose pass filled its forward batch or failed is flagged (`personal_notify_org_state.backlog`) and stays a candidate. Held-only organizations are passed only when their re-check is due. — Cost if wrong: an event committed more than five minutes after its transaction started, in an organization with nothing else going on, is not announced. Pinned by `TestTheCandidateScanUsesTheRecordedIndex` (EXPLAIN with sequential scans off), `TestTheScanStartsAtTheCursor`, `TestABacklogIsWorkedOff`, `TestHeldRowsDoNotKeepOtherOrganizationsOut`.
- **R23 (F3) Device notices batch in the personal path:** queued device notices are taken at once, then at most every 15 minutes per organization (`devices_announced_at`), summed into one notice counting the devices, whatever the channel setting; device items are never folded into summaries, so no summary ever counts notices. Pinned by `TestDeviceNoticesAreBatchedWithoutAChannel`.
- **R24 (F4) Held re-checks rotate:** the longest-unchecked rows first (`checked_at`, bumped on every re-check that leaves a row held; `decided_at` keeps meaning when the state began). Pinned by `TestHeldReCheckRotates` (502 held rows, the last one unmuted).
- **R25 (F5) Item writes are bulk:** open summaries and recent singles of all recipients in one read each, then summaries, items, moves and growth in one statement each.
- **R26 (F6) One announcement per alert and severity across passes** (`personal_notify_alert_announced`); an `unsnoozed` event clears it (the end of a snooze announces anew); a resolve clears it. Pinned by `TestHeldOpeningAndALaterRiseAnnounceOnce`.
- **R27 (F7) The personal request notice** is queued in the announcement's transaction after the locked, database-clock status check, from the single request read. Pinned by `TestNotifierQueuesThePersonalNoticeWithoutChannels`, `TestNotifierReadsTheRequestOnce`.
- **F8** fixture rows for the installation and person layers and the new tables. **F9** superseded by fix round 2 (N1): the two `alert_events` indexes are plain builds in 00156, documented in `docs/upgrades.md`. **F10** `(org_id, user_id)` indexes on items and told rows for the membership cascade.
- **R28 (F11, coordinator's rulings):** (a) a resolve still reaches the persons who were told, even during a mute — 2.147's all-clear principle overrides the spec's "muted alerts never notify" for the resolve only; **to be recorded as a spec amendment**. (b) A request's requester does not get its "waits for approval" notice (`Notice.ExcludeUser`, `personal_notify_queue.exclude_user_id`). (c) The device text counts devices. (d) Read-on-open per entry stays as built. (e) The stale test name in Review Focus is fixed.

## Fix round 2 (re-review of 2026-11-30)
- **N1:** migration 00158 (`CREATE INDEX CONCURRENTLY`, `NO TRANSACTION`) is gone: outside a transaction it waits for every other transaction, including a second manager's session waiting in `pg_advisory_lock` for the migration lock, a cycle through Go that Postgres cannot detect. The two `alert_events` indexes are plain builds in 00156 (one scan under a SHARE lock at the upgrade, documented in `docs/upgrades.md` beside 00079). `TestTheCandidateScanUsesTheRecordedIndex` and the migration round trip still pass.
- **R29 (N2, coordinator's ruling) A snooze that runs out by itself ends a mute like an unsnooze:** an announcement made before the snooze ended does not count, so a rise held during it is announced when the snooze is over (`beforeSnoozeEnded`; the announced record is upserted with the new time). Pinned by `TestASnoozeThatEndsByItselfAnnouncesAnew`, `TestBeforeSnoozeEnded`. The end of a silence or maintenance window is covered by fix round 3 (R30).

## Fix round 3 (coordinator, 2026-11-30)
- **R30 The end of a silence or maintenance window ends a mute like a snooze:** an announcement made before a window covering the alert ended does not count, so an event held under the window is announced when it is over. The end comes from `alerts.SQLStore.LatestCoverageEnd` (the escalation anchor's function: host, group, monitoring-group, cluster and vantage-host windows, silences and maintenance alike) over (announced_at, now], capped at `Retention`; it is asked only for an alert that was announced at that severity before and is being announced again in this pass. Pinned by `TestAWindowThatEndsAnnouncesAnew` (silence, maintenance). Like a snooze, a window that ends without any event held under it announces nothing: the pass decides events, it does not watch mutes.
