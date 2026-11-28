# Monitoring groups: manual members and exclusions (backlog 4.1) — implementation plan

**Goal:** close backlog row 4.1 (`grep -nE "^\| 4\.1 " docs/BACKLOG.md`). The selector half shipped in v0.3b-2; this adds the outstanding half. Owner's decision (2026-11-28): a group's hosts are the hosts its selector matches, plus manually added hosts, minus manually excluded hosts, everywhere a monitoring group is used: checks bound to the group, rules scoped to it, alert routes, monitoring-group maintenance and silence windows (4.13), probe vantage groups, the fleet's group filter, and the editor's preview and match count.

**Architecture:** one membership function in `internal/checks` (`memberSet`: selector matches ∪ added − excluded) and one place that feeds it (`Service.expandGroups`: the group's selector through the `HostMatcher` port, an empty selector matching nothing, plus the group's rows of a new table). `loadResolveBundle` builds `groupHosts` through it, so the resolver, the 3.19 cache, `GroupsForHost` (alert routing, muting through `alerts.GroupMembership`), `ResolveForEvaluation` (rule scope) and `EffectiveHost` follow at once. The readers that expanded a stored selector themselves move onto the service: probe vantages (`ExpandStored` → `GroupMembers`), the fleet roster (its own `selector.ParseStored` → `GroupMembers`) and `rules.HostStates` (its group-selector SQL is removed; the fleet maps roll-ups onto the roster). Migration 00147 adds `monitoring_group_hosts` with composite FKs, RLS and resolve-generation triggers. API: a members list and a PUT/DELETE per host; the preview takes the group. GUI: a Hosts dialog per group.

**Spec:** the backlog row and the owner's decision in the dispatch. Context: 4.13 (window resolution through `GroupsForHost`), 3.59 (`host.kind`, `ParseStored`, `ExpandStored`), 3.19 (resolve generation, 00143/00145), 3.13a (vantage groups), 4.30 (unmonitored hosts count).

## Global Constraints
- Layers per `CLAUDE.md`: handlers call `checks.Service`; the store is the only SQL; `probes` and `rules` learn membership through their ports only.
- Tests: `go test -race -timeout 900s ./internal/{checks,probes,rules,app,backup,db}/...`, `internal/api` with `-timeout 1800s -run`; never `go test ./...`, `make test` or `internal/e2e`. `golangci-lint run`, `gofmt -s -l` clean. SPA: vitest on touched files, `npm run lint`, `npx tsc --noEmit`.
- Migration 00147, additive. Backup fixture row for the new table. sqlc and the OpenAPI client regenerated, never hand-edited. No proto change. No exact time compares (Go ns vs Postgres µs).

## Rulings
- **R1 One membership rule, one place.** `memberSet(selected, rows)` = selector matches ∪ added − excluded, used by `loadResolveBundle` and by `GroupMembers`/`GroupHosts`; nothing else evaluates a group's selector to answer "is this host in the group" (`ExpandStored` stays only for `AffectedHostsForGroup`'s before/after selector texts, a push hint). — Why: the owner's list of consumers is exactly the readers of these two entry points. — Cost if wrong: a consumer missed reads the selector alone; `TestGroupMembershipReachesEveryConsumer`-style tests per consumer pin it.
- **R2 A group may have no selector (manual only).** An empty selector is accepted on save and preview and matches no host; added hosts still count. A non-empty selector is held to `selector.Parse` as before. — Why: a fixed list of hosts with no tag in common is the case manual members exist for. — Cost if wrong: an empty selector could be a mistake; the editor's preview says "no host matches" and the field's hint explains the empty case.
- **R3 One table, one row per (group, host), `mode` `added` or `excluded`.** Setting a host's mode replaces its other mode (upsert), so a host is never both; removing the row returns it to "selector decides". Exclusion is applied last in `memberSet`, so it beats both the selector and (should both ever be present) an add. — Why: two tables would let the same host be added and excluded and need a precedence rule users must learn. — Cost if wrong: none; a second mode is a CHECK value.
- **R4 Deletes cascade.** Composite FKs `(org_id, group_id) → monitoring_groups (org_id, id)` and `(org_id, host_id) → hosts (org_id, id)`, both `ON DELETE CASCADE`: deleting a host or a group removes its rows. Cross-org safety by the same FKs (a row can never pair one organization's group with another's host) plus the RLS pair; a store write naming a foreign or missing group or host violates an FK and reads `ErrNotFound` (404), as a foreign group reads elsewhere.
- **R5 Resolve generation.** Triggers on the new table in 00143's style (`AFTER INSERT OR DELETE`, `AFTER UPDATE … WHEN (OLD.* IS DISTINCT FROM NEW.*)`, the shared once-per-transaction function), so the heartbeat cache, routing, rule evaluation and muting see a change on their next read. A cascade from a host or group delete fires them too (harmless: the once-per-transaction mark).
- **R6 Unmonitored and client hosts can be added.** Membership ignores the monitored flag, as the selector does (4.13 R2, 4.30); the resolver's monitored gate still decides whether checks run. — Cost if wrong: an operator sees an unmonitored member marked "not monitored" in the list, as in the preview.
- **R7 API.** `GET /orgs/{org}/monitoring-groups/{id}/members` → `{count, hosts:[{id, name, monitored, source}]}` with `source` ∈ `selector | added | excluded`, every host the selector matches or that has a row, `count` = members (not excluded). `PUT …/members/{host_id}` body `{mode: added|excluded}` → the entry. `DELETE …/members/{host_id}` removes the entry, 404 when there is none. `POST …/monitoring-groups/preview` takes an optional `group_id`: the typed selector with that group's saved entries applied, hosts carrying `source`, `count` = members. Selector-only callers see the same answer as before plus `source: selector`. — Why: the preview is the editor's match count, which the owner listed.
- **R8 Permissions** as for editing groups: `checks.read` reads the list, `checks.write` writes entries.
- **R9 Audit.** PUT and DELETE are audited (`setMonitoringGroupMember`, `removeMonitoringGroupMember`, object type `monitoring_group`, object id the group) with a summary naming the host and the group: `added host "web-1" to monitoring group "db"`, `excluded host … from …`, `removed the manual entry for host … in monitoring group …`.
- **R10 Pushes.** An entry change pushes the host's configuration when a definition binds to the group (`AffectedHostsForGroupHost`, the same "nothing bound, nothing to push" rule as `AffectedHostsForGroup`); a group's update and delete also push its added hosts.
- **R11 Fleet.** The roster narrows by `GroupMembers`; `rules.FleetFilter` loses `GroupID` and `HostStates` its group-selector SQL (a second, selector-only membership). The handler maps roll-ups onto the roster, as it already does, so a group-filtered page reads the organization's roll-ups unfiltered by group — the unfiltered page's cost. A deleted or foreign group still matches no host.
- **R12 Probe vantages** call `GroupMembers(org, group)` (`ErrNotFound` for a deleted group, skipped as before) instead of `GetGroup` + `ExpandStored`.
- **R13 GUI.** A "Hosts" row action on the monitoring-groups list (readers too) opens a dialog listing the group's hosts with a badge "via selector", "added" or "excluded"; a writer adds a host (search over all hosts), excludes a selector host, and removes an entry ("Remove" for an added host, "Include again" for an excluded one). Entries apply immediately, outside the editor's Save. The editor's preview passes the group when editing, so its count is the membership. The selector field is optional, with the hint naming the manual-only case. Window and route copy that said "the hosts its selector matches" says "the group's hosts". — Left out: actions on the host page (a later item), an MCP tool for entries.
- **R14 Skew.** An older manager during a rolling upgrade ignores the new rows (it resolves groups by selector alone) and fails to parse an empty selector, which fails its resolve of that organization until it is replaced: add manual members and create manual-only groups after every manager runs this release. Noted in `docs/upgrades.md`.

## Review Focus
- Membership arithmetic incl. exclusion of an added host and an empty selector (`TestMemberSet`, `TestGroupsForHostAppliesMembers`).
- The cache sees an entry write through the token (`TestResolveGenerationMovesOnEveryInputWrite` cases "member added", "member excluded", "member mode flipped", "member removed").
- Cross-org: a foreign host or group is 404 and writes nothing (`TestSQLStoreGroupMembersCrossOrg`, API `TestMonitoringGroupMembersCrossOrg`).
- Cascades on host and group delete (`TestSQLStoreGroupMembersCascade`).
- Consumers: resolver binds a group check to an added host and not to an excluded one (`TestResolveAppliesGroupMembers`), vantages (`TestVantageCandidatesUseGroupMembers`), fleet (`TestFleetGroupFilterAppliesMembers`), preview (`TestMonitoringGroupPreviewAppliesMembers`), muting/routing through `GroupsForHost`.
- Backup round trip with the new table.

## Task 1: Schema and store
**Files:** `internal/db/migrations/00147_monitoring_group_hosts.sql`, `internal/db/queries/checks.sql`, `internal/checks/store_sql_members.go`, tests, `internal/backup/fixture_test.go`, `internal/checks/resolve_generation_store_test.go`.
- `Store`: `ListGroupMembers(ctx, org) ([]GroupMember, error)`, `SetGroupMember(ctx, GroupMember) (GroupMember, error)`, `DeleteGroupMember(ctx, org, group, host) error`. Commit `feat(checks): store manual members and exclusions of monitoring groups`.

## Task 2: Membership in the service
**Files:** `internal/checks/group_members.go`, `groups.go`, `resolver.go`, `affected.go`, tests.
- `memberSet`, `expandGroups`, `GroupMembers`, `GroupHosts`, `PreviewGroup`, `SetGroupMember`, `RemoveGroupMember`, `AffectedHostsForGroupHost`; empty selector. Commit `feat(checks): resolve monitoring groups with manual members and exclusions`.

## Task 3: Consumers outside checks
**Files:** `internal/probes/{ports,vantages}.go`, `internal/rules/{states,states_store}.go`, `internal/api/fleet_handlers.go`, tests.
- Commit `feat(fleet): filter and probe by a monitoring group's members`.

## Task 4: API
**Files:** `internal/api/monitoring_group_member_handlers.go`, `monitoring_group_handlers.go`, tests; `web/src/api/schema.d.ts` regenerated.
- Commit `feat(api): manage a monitoring group's members and exclusions`.

## Task 5: GUI
**Files:** `web/src/api/hooks/useChecks.ts`, `web/src/features/checks/{MonitoringGroupsPage,GroupMembersDialog,useMonitoringGroupListActions}.tsx`, `web/src/i18n/{en,de}/{checks,maintenance,notifications}.ts`, tests.
- Commit `feat(web): add and exclude hosts in a monitoring group`.

## Task 6: Docs
- Backlog 4.1 → done; `docs/upgrades.md`. Commit `docs: backlog 4.1 done`.
