# Monitoring-group silence resolution (backlog 4.13) — implementation plan

**Goal:** close backlog row 4.13 (`grep -nE "^\| 4\.13 " docs/BACKLOG.md`): a maintenance or silence window can target a monitoring group, and it mutes the alerts of the hosts the group's selector matches when the alert is judged.

**Architecture:** every mute answer already goes through one query, `ListMaintenanceWindowsForTarget` (`queries/alerts.sql`), read by `alerts.SQLStore.WindowsFor` (alert list and detail labels, the `muted` filter, the follower's resolve and escalation gates) and `LatestCoverageEnd` (the escalation anchor). The query gains monitoring-group windows as *candidates* whenever the target has a host, and returns the host it resolved for the target (an alert's own, a guest's node, a standalone node). The store keeps a candidate only when the host is in the group now, asking a new port, `alerts.GroupMembership` (`GroupsForHost(ctx, org, host) ([]uuid.UUID, error)`), at most once per call and only when a candidate exists. Production wires the port to `checks.Service.GroupsForHost` through the existing `app.NewAlertRouteGroups` adapter, and `GroupsForHost` now reads the 3.19 resolve-generation cache when the service has one. The API's enums open to `monitoring_group`; the window dialog offers the kind.

**Spec:** the backlog row. Context: 4.1 (selector half), 4.10, 4.11, 4.30 (every member, unmanaged included), 3.19 (resolve-generation cache), 3.32 (`ResolveForEvaluation`), 3.133a (cluster target, the last target kind added).

## Global Constraints
- Layers per `CLAUDE.md`; the alerts store learns membership only through its port, never imports `internal/checks`.
- Tests: `go test -race -timeout 900s ./internal/{alerts,checks,alertroutes,app,maintenance}/...`, `internal/api` with `-timeout 1800s -run`; never `go test ./...`, `make test` or `internal/e2e`. `golangci-lint run` and `gofmt -s -l` clean. SPA: vitest on touched files, `npm run lint`, `npx tsc --noEmit`.
- No migration (00050 already admits the kind, its FK cascades on group delete). Generated code via `sqlc generate` and `npm run api:gen`.
- Conventional Commits, footer `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.

## Rulings
- **R1 Membership is evaluated when the alert is judged, not snapshotted.** Each `WindowsFor`/`LatestCoverageEnd` call asks which groups the target's host is in now. — Why: the owner's ruling in the dispatch; a host tagged into the group later is silenced, one tagged out is not. — Cost if wrong: a window cannot promise "exactly these hosts"; a snapshot needs a membership table (4.1's territory).
- **R2 Only the selector counts.** Priority (a tie-break between groups' check definitions) and the name do not; the monitored flag does not either: an unmonitored host the selector matches is covered, as alert routes already treat it (4.30). 4.1's manual members and exclusions do not exist yet; they must extend `checks.Service`'s group expansion (`loadResolveBundle`'s `groupHosts`), which routing, rule evaluation and now mutes all read, so one change there reaches all three. — Cost if wrong: an operator expecting unmonitored hosts to be left out sees them muted, which only affects hosts that alert at all.
- **R3 Resolve in Go after the query, only when a candidate exists.** The query cannot evaluate a selector (it is parsed per group); passing group ids in would cost a membership lookup on every call, even in the common organization with no such window. — Why: zero added cost without monitoring-group windows; otherwise one lookup per call. — Cost if wrong: candidate rows travel that are then dropped (one row per active monitoring-group window per call).
- **R4 `checks.Service.GroupsForHost` reads the 3.19 cache when configured.** One token read per call, inputs reloaded when the token moves or after a minute; the token covers monitoring groups, host tags and hosts (migration 00143), i.e. everything a selector reads. Routing (`alertroutes` follower and API) reads through it too. — Why: without it every mute call with a candidate expands every group's selector (one query per group). — Cost if wrong: none known; 3.32 already reads group membership for rule evaluation the same way.
- **R5 A host-less alert is covered through the host the query already resolves** (a guest's current node, a standalone cluster's node), the same host an inventory-group window uses; a cluster alert with no such host is not reached by a monitoring-group window, as it is not by a host or inventory-group window.
- **R6 Monitoring-group windows guard no run** (`maintenance.Service.HostsInMaintenance` unchanged, as for clusters): a monitoring group is a monitoring notion; scheduled runs target inventory. The dialog says so, as it does for clusters. — Cost if wrong: an operator expecting a maintenance window on a monitoring group to pause runs must use the inventory group; adding it later is a port on the maintenance service.
- **R7 The escalation anchor applies today's membership to past stretches** (`LatestCoverageEnd`), consistent with R1; there is no history of membership to consult.
- **R8 Failures.** A membership lookup error fails the call (the follower's tick retries, the list answers 500), as a routing lookup does; it is never read as "in no group", which would page through a silence. A store without the port wired logs each candidate window and lets it suppress nothing (the existing best-effort shape for a window that cannot be evaluated); production wires both stores.
- **R9 API:** `target_kind` gains `monitoring_group` on the window DTO, the body and the calendar DTO. A group from another organization or a deleted one fails the composite FK and is refused 400 like any unknown target. Deleting a group deletes its windows (00050's cascade), as for hosts and inventory groups.
- **R10 Skew:** an older manager during a rolling upgrade neither offers nor resolves the kind; its follower may notify for a host muted only through a monitoring-group window until it is replaced. Noted in `docs/upgrades.md`.

## Review Focus
- A host matching the group's selector is muted; a host outside it is not; a host tagged in after the window was created is muted, one tagged out is not (`TestWindowsForResolvesAMonitoringGroupBySelectorNow`).
- A guest's cluster alert is muted through its node's group (`TestWindowsForGuestFollowsItsNodeIntoAMonitoringGroup`).
- No lookup without a candidate window; one lookup per call with several (`TestWindowsForAsksMembershipOnlyForAMonitoringGroupCandidate`).
- A lookup error is returned, not read as "no group" (`TestWindowsForReturnsAMembershipError`); an unwired store suppresses nothing and logs (`TestWindowsForWithoutMembershipSuppressesNothing`).
- The escalation anchor sees a monitoring-group stretch (`TestLatestCoverageEndSeesAMonitoringGroupWindow`).
- `GroupsForHost` loads once per generation and sees a write at once (`TestGroupsForHostReadsTheResolveCache`).
- End to end through the API: create the window on a group, the alert lists as muted, untagging the host unmutes it; another organization's group is refused (`TestMonitoringGroupSilenceMutesItsHosts`).
- The dialog offers monitoring groups and sends `target_kind: monitoring_group`; the list names the target (`WindowDialog` / `MaintenancePage` tests).

## Task 1: `GroupsForHost` through the resolve cache
**Files:** `internal/checks/groups.go`, `internal/checks/resolve_cache.go`, `internal/checks/resolve_evaluation_test.go`.
- [x] Failing test, then `GroupsForHost` reads `cachedResolveInputs` when the cache is on. Commit `perf(checks): read monitoring-group membership through the resolve cache`.

## Task 2: Resolve monitoring-group windows in the alerts store
**Files:** `internal/db/queries/alerts.sql` (+ `sqlc generate`), `internal/alerts/store_sql_read.go`, `store_sql_coverage.go`, `store_sql.go` (port, setter), `internal/alerts/store_sql_group_test.go` (new), `internal/alertroutes/follow.go`, `internal/app/app.go`, `internal/api/apitest/apitest.go`.
- [x] Failing integration tests, then the query's candidates and target host, the post-filter shared by both readers, the port and its wiring. Commit `feat(alerts): mute the hosts a monitoring-group window's selector matches`.

## Task 3: API
**Files:** `internal/api/maintenance_handlers.go`, `calendar_handlers.go`, `internal/api/maintenance_group_test.go` (new).
- [x] Failing API test, then the enums. Commit `feat(api): accept monitoring-group maintenance and silence windows`.

## Task 4: GUI
**Files:** `web/src/api/schema.d.ts` (generated), `web/src/features/maintenance/WindowDialog.tsx`, `time.ts`, `web/src/i18n/{en,de}/maintenance.ts`, tests.
- [x] Failing tests, then the kind, its group picker and hint, the list label. Commit `feat(web): target a monitoring group from the window dialog`.

## Task 5: Docs
- [x] Backlog 4.13 → done, 4.1/4.10/4.11 notes; `docs/upgrades.md`. Commit `docs: backlog 4.13 done`.
