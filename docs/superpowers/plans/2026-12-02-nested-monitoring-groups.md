# Nested monitoring groups (backlog 4.1a, 4.1b) — implementation plan

**Goal:** a monitoring group may hang under a parent group (5 levels, no cycles) with a membership mode; a child's members count for every ancestor; check definitions and rules resolve "descendant overrides ancestor, then priority, then age/id", flagging ties with different values as conflicts; everything that adds up (windows, silences, routes, status components, vantages, fleet filter) covers `members(G)`.

**Architecture:** one neutral pure package `internal/grouptree` holds the tree (ancestors, depth, path, subtree) and the precedence procedure (`Decide`: drop candidates with a descendant among the candidates, drop switched-off survivors, rank by priority → older → smaller id, flag a tie with different values). `checks` (definitions), `rules` (rules) and `notifyprefs` (the filter step only) call it, so the mirrors cannot drift; one shared case table (`internal/grouptree/grouptreetest`) is run by all three test suites. Membership stays computed on demand in `checks.Service.expandGroups`, which now builds the org's tree once and returns `members`, `direct` and `via`; every consumer reads it through `GroupMembers` / `GroupsForHost`. Migration 00168 adds `parent_id` + `membership_mode` with a deferred composite FK, a cycle/depth trigger under a per-org advisory lock and a statement-level re-parenting delete trigger.

**Tech Stack:** Go, PostgreSQL (goose, sqlc), huma/OpenAPI, React SPA (TanStack Query, Vitest), MCP tools over the REST API.

**Spec:** `docs/superpowers/specs/2026-12-02-nested-monitoring-groups-design.md` (owner-approved 2026-12-02); backlog rows 4.1a, 4.1b.

## Global Constraints
- Layers per `CLAUDE.md`: handlers decode → service → store; `rules` and `checks` never import each other; `grouptree` imports nothing of ours.
- TDD per task, commit per task. Tests: `go test -race -timeout 900s ./internal/<pkg>/...`; `internal/api` with `-timeout 1800s -run`; never `go test ./...`, `make test`, `internal/e2e`. `golangci-lint run` + `gofmt -s -l` clean before each commit.
- Migration 00168, additive. Backup fixture row with a parent and a mode; `internal/backup` tests. sqlc and the OpenAPI client regenerated, never hand-edited. No agent protocol change.
- No exact time compares (Go ns vs Postgres µs). No order-dependent outcome.
- **Golden:** a flat installation resolves exactly as before — every existing resolver/rules/notifyprefs fixture passes unchanged, and randomized flat inputs match a legacy oracle kept in the tests.

## Rulings
- **R1 Neutral package** `internal/grouptree` (tree + `Decide` + `DropAncestors`) used by checks, rules and notifyprefs; the shared case table lives in `internal/grouptree/grouptreetest` (non-test package, data only) and is run by grouptree, checks and rules. — Why: one procedure, lockstep by construction. — Cost if wrong: a fourth importer; none functional.
- **R2 Depth is 1-based**: a top-level group has depth 1; the deepest allowed is 5. — Why: "up to 5 levels" reads directly. — Cost if wrong: an off-by-one in a constant.
- **R3 Deferred FK + statement-level AFTER DELETE trigger.** The composite FK `(org_id, parent_id) → (org_id, id)` is `DEFERRABLE INITIALLY DEFERRED`; a `FOR EACH STATEMENT` trigger with `REFERENCING OLD TABLE` moves every surviving child of a deleted group to its nearest surviving ancestor (mode cleared at top level). — Why: a BEFORE-row trigger aborts multi-row deletes (organization cascade: "tuple already modified by an operation triggered by the current command"), and an AFTER-row trigger fires after the immediate NO ACTION check. — Cost if wrong: a dangling parent surfaces at commit as an FK error; pinned by tests for single, multi-row and organization deletes.
- **R4 Cycle/depth guard** is a BEFORE INSERT/UPDATE OF parent_id row trigger that takes `pg_advisory_xact_lock` per organization, then walks up (fresh snapshot per statement under READ COMMITTED) and measures the subtree height; it raises `check_violation` with constraint `monitoring_groups_tree`, which the store maps to `ErrInvalidInput`. The service pre-checks the same rules from the group list for readable messages; the trigger's lock is the call's "per-org lock", held by the writing transaction. — Cost if wrong: a race reaches the trigger and returns its terser message.
- **R5 Generation bumps need no new trigger**: 00143's `monitoring_groups_resolve_generation_upd` fires on any column change, so parent/mode writes and the re-parenting UPDATE bump it; pinned by new cases in `TestResolveGenerationMovesOnEveryInputWrite`.
- **R6 Switched-off rules**: disabled group rules enter the group candidates; after the descendant filter disabled survivors are dropped (no effect between unrelated groups, as today). When no enabled group candidate survives, the group layer is empty and the organization rule may still win, exactly as a flat group's disabled rule lets it today; the view names the blocking rule ("switched off by"). — Cost if wrong: the owner expected org rules blocked too; one branch in `rules`.
- **R7 Vantage specificity first**: `Decide` runs per specificity class (rules naming a vantage, then rules for every vantage); a class whose decision is empty (no candidates, or all switched off) passes to the next.
- **R8 Several rules of one group for one tuple** are reduced per group first (enabled before disabled, then older, then smaller id), as today's order within a group; the rest are shadowed.
- **R9 Conflict values**: rules compare `Source` + `For`; definitions compare plugin, canonical params, interval and enabled. A conflict lists every enabled top-priority survivor (winner first) when there are ≥2 and their values differ.
- **R10 Check definitions keep "disabled competes as a value"**: a disabled descendant definition removes the key (it wins); an unrelated disabled one still wins only by priority, as today. Recorded as a per-package expectation in the shared table (`WantChecks`).
- **R11 Shadowed order unchanged**: losers stay sorted by today's candidate order; only the winner choice changes, so flat answers are byte-identical.
- **R12 notifyprefs** applies the descendant filter per cell among the groups that set the cell, then today's priority / ties-go-to-on rule; no conflict flag.
- **R13 Ancestry travels with the host's groups**: `rules.GroupRank` and `notifyprefs.GroupRef` gain `ParentID`; because `members(child) ⊆ members(parent)`, a host's group list contains every ancestor of each of its groups, so no new port is needed for precedence.
- **R14 Members listing**: `GroupHost` gains `Via` (the child it comes through) and two sources: `child` (inherited, not direct) and `filtered` (an own `added` entry that `within_parent` or an ancestor's exclusion keeps out). Selector matches filtered out are not listed. `count` = `members(G)`. Via is the first child by name whose members contain the host.
- **R15 Preview applies the tree**: the preview body takes optional `parent_id` and `membership_mode` (and `group_id` as today); the typed selector is substituted into the saved tree, so the editor's count is the would-be `direct` set (plus descendants for a saved group).
- **R16 AffectedHostsForGroup(ctx, org, group, selectors...)** keeps its selector texts (the over-approximation for a selector change) and adds the group's `members(G)`, descendants included; it answers only when a definition binds to the group, an ancestor or a descendant. The update handler joins the answer before and after the write, the delete handler the answer before plus each former child's after. — Why: a host's precedence and inheritance change only by entering/leaving `members(G)`; re-parented `within_parent` children can grow. (Changed from the first draft, which dropped the selectors: keeping them kept 4.1's tests and behaviour unchanged.)
- **R17 List counts**: the list DTO gains `member_count` (with descendants) and `direct_count`, from the (cached) resolve bundle. The spec says the count "stays"; the list had none, so it is added.
- **R18 Conflict endpoint** `GET /orgs/{org}/rules/{id}/conflicts` (checks.read): the hosts where this group rule ties with a different value; `rules.Service.Conflicts` through a new port `GroupHosts` (`GroupMembers`, `GroupRanksForHost`), adapted in `internal/app`. A non-group rule answers an empty list.
- **R19 Paths**: a group's `path` is its ancestors' names root first (excluding itself, per the spec); effective answers carry `origin_path`, the full chain ending with the origin group.
- **R20 Switched-off tuples with no winner** are a separate `switched_off` list on the effective-rules answer (`rules.ResolveView`); `rules.Resolve` keeps its signature and evaluation never sees them.
- **R21 Mode default**: a parent without a mode is `within_parent` (service); the dialog defaults to `independent` under a folder (empty selector, no added hosts).
- **R22 MCP**: the assistant has no monitoring-group create/update tool today (2.152 shipped entry tools only), so "the group write tools gain the parent and the mode" has nothing to extend. Closest workable: the read tools' descriptions name the path, depth, mode and via-membership (the REST answers carry them); no new write tool. — Cost if wrong: a follow-up row adds `create/update_monitoring_group`.
- **R23 PUT stays a full replace**: an update without `parent_id` moves the group to the top level, like every other omitted field of the body. — Why: one body for create and update, as for every other group field. — Cost if wrong: an API client that does not know the field un-nests a group; named in `docs/upgrades.md`.
- **R24 Conflict badges name the tied groups inline** (path and rule) rather than linking: the effective-rule entries also render outside the router (the host checks row disclosure). — Cost if wrong: one click more to the groups page.
- **R25 Host groups card on the Checks tab** (checks.read), not shown for an unmonitored host, whose tab is the monitoring-off hint. — Cost if wrong: a later move to the overview tab.
- **R26 notifyprefs' per-group settings view** keeps showing a group alone; only the delivery decision (`Effective` with the host's groups) applies the descendant filter. — Cost if wrong: the settings matrix shows a group's own value where an ancestor's would apply for a host in it.

## Review Focus
1. The non-transitive example (A p10 parent of B p0, C p5 unrelated → C) and "descendant beats higher-priority ancestor" — shared cases in `grouptreetest.Cases`, run by `TestDecideSharedCases`, `TestWinningDefinitionsSharedCases` (checks), `TestResolveSharedCases` (rules).
2. Flat installations unchanged — `TestResolveMatchesLegacyOnFlatGroups` (rules), `TestWinningDefinitionsMatchLegacyOnFlatGroups` (checks), `TestEffectiveFlatGroupsUnchanged` (notifyprefs), all existing fixtures untouched.
3. Membership formula — `TestExpandTreeMembership`: within_parent vs independent, an ancestor's exclusion removing a host from an independent child, a host reaching the parent only through a child, a folder parent; invariant `members(child) ⊆ members(parent)`.
4. Tree integrity in the database — `TestTreeTriggerRefusesCycleAndDepth`, `TestTreeTriggerRefusesConcurrentCycle` (two transactions), `TestDeleteReparentsChildren` (single raw-SQL delete, multi-row delete, organization delete).
5. Switching off and specificity — shared cases `disabled descendant blocks ancestor`, `disabled unrelated has no effect`, `vantage-specific first`; plus `TestResolveGenerationMovesOnEveryInputWrite` cases `parent set`, `mode changed`, `group with children deleted`.

## Task 1: Schema, store, backup
**Files:** `internal/db/migrations/00168_monitoring_group_tree.sql`, `internal/db/queries/checks.sql`, `internal/checks/{groups.go,store_sql.go}`, `internal/checks/store_sql_tree_test.go`, `internal/checks/resolve_generation_store_test.go`, `internal/backup/fixture_test.go`.
**Interfaces:** `Group{…, ParentID *uuid.UUID, Mode MembershipMode}`; `MembershipMode` = `""|within_parent|independent`; store `Create`/`Update` write both; tree-trigger refusal → `ErrInvalidInput`; FK to a missing/foreign parent → `ErrInvalidInput`.
**Tests:** `TestTreeTriggerRefusesCycleAndDepth` (self, child-of-descendant, depth 6 by insert and by moving a subtree), `TestTreeTriggerRefusesConcurrentCycle`, `TestDeleteReparentsChildren` (to grandparent keeping mode; to top level clearing mode; multi-row; org delete succeeds), `TestModeRequiresParent` (CHECK), generation cases. Commit `feat(checks): store a parent and membership mode for monitoring groups`.

## Task 2: grouptree
**Files:** `internal/grouptree/{tree.go,decide.go,*_test.go}`, `internal/grouptree/grouptreetest/cases.go`.
**Interfaces:** `New([]Node{ID, ParentID}) Tree`; `Tree.Ancestors(id) []uuid.UUID` (nearest first), `Depth(id) int`, `Subtree(id) []uuid.UUID`, `Children(id)`, `IsAncestor(a, d) bool`; `Candidate{Group, Priority, CreatedAt, Off, Value}`; `Tree.Decide([]Candidate) Decision{Winner int (-1 none), Overridden, SwitchedOff, Conflict []int}`; `Tree.DropAncestors(ids) (keep, dropped)`; `grouptreetest.Case{Name, Groups, Entries, Want, WantChecks}`.
**Tests:** `TestDecideSharedCases`, `TestDecideOrderIndependent` (shuffled ×100), `TestTreeAncestorsDepthSubtree`. Commit `feat(grouptree): one precedence procedure for nested monitoring groups`.

## Task 3: Membership along the tree
**Files:** `internal/checks/{group_members.go,group_tree.go,groups.go,resolver.go,affected.go}`, tests.
**Interfaces:** `expandGroups` → `treeMembership{members, direct map[id]set; via map[id]map[host]id}` over all org groups; `GroupMembers`/`GroupsForHost` read `members`; `GroupHosts` adds `SourceChild`/`SourceFiltered` + `Via`; `PreviewGroup(ctx, org, PreviewInput{GroupID?, Selector, ParentID?, Mode})`; `GroupCounts(ctx, org) map[id]{Members, Direct}`; `CreateGroup`/`UpdateGroup` validate parent (same org, no cycle, depth ≤ 5, mode only with parent, default within_parent); `GroupTree(ctx, org)` for paths; `AffectedHostsForGroup(ctx, org, id)` per R16.
**Tests:** `TestExpandTreeMembership` (table), `TestGroupsForHostIncludesAncestors`, `TestGroupMembersIncludesDescendants`, `TestGroupHostsMarksViaAndFiltered`, `TestPreviewGroupAppliesParent`, `TestUpdateGroupRefusesBadParent` (cycle, depth, other org, mode without parent), `TestAffectedHostsForGroupCoversTree`. Commit `feat(checks): resolve monitoring group membership along the tree`.

## Task 4: Precedence in checks, rules, notifyprefs
**Files:** `internal/checks/{resolver.go,effective.go}`, `internal/rules/resolve.go`, `internal/notifyprefs/resolve.go`, `internal/app/{rules_ports.go,personalnotify_ports.go}`, `internal/api/rule_handlers.go` (adapter only), tests.
**Interfaces:** checks `bundle.decideKeys(host) map[key]keyDecision`; `Service.EffectiveHostDetail(ctx, org, host) ([]EffectiveDefinition{Definition, Overrides, Conflict []Definition}, error)`; rules `GroupRank.ParentID`; `Effective{…, Overrides, Conflict []Rule}`; `ResolveView(rules, host) View{Effective, SwitchedOff []SwitchedOff{Tuple, Severity, By []Rule, Blocked []Rule}}`; `notifyprefs.GroupRef.ParentID`.
**Tests:** `TestWinningDefinitionsSharedCases`, `TestWinningDefinitionsMatchLegacyOnFlatGroups`, `TestEffectiveHostDetailReportsOverridesAndConflict`; `TestResolveSharedCases`, `TestResolveMatchesLegacyOnFlatGroups`, `TestResolveViewSwitchedOff`, `TestResolveConflictEqualValuesNotFlagged`; `TestEffectiveDescendantBeatsAncestor`, `TestEffectiveFlatGroupsUnchanged` (notifyprefs). Commit `feat(rules): descendants override ancestors in group precedence`.

## Task 5: Conflicts on demand
**Files:** `internal/rules/conflicts.go`, `internal/app/rules_ports.go`, tests.
**Interfaces:** `type GroupHosts interface{ GroupMembers(ctx, org, group) ([]uuid.UUID, error); GroupRanksForHost(ctx, org, host) ([]GroupRank, error) }`; `WithGroupHosts`; `Service.Conflicts(ctx, org, ruleID) ([]HostConflict{HostID, With []Rule}, error)`.
**Tests:** `TestConflictsListsTiedHosts`, `TestConflictsNonGroupRuleEmpty`. Commit `feat(rules): list the hosts where a group rule is in conflict`.

## Task 6: API, OpenAPI, client
**Files:** `internal/api/{monitoring_group_handlers.go,monitoring_group_member_handlers.go,rule_handlers.go,host_check_handlers.go}`, `internal/api/apitest` wiring, tests; `web/src/api/schema.d.ts` regenerated.
**Interfaces:** group DTO + `parent_id`, `membership_mode`, `depth`, `path`, `member_count`, `direct_count`; body + `parent_id`, `membership_mode`; preview body + `parent_id`, `membership_mode`; member DTO `source` + `child|filtered`, `via {id,name}`; effective rule + `origin_path`, `overrides`, `conflict`; answer + `switched_off`; host check + `source_path`, `overrides`, `conflict`; `GET /rules/{id}/conflicts`.
**Tests:** `TestMonitoringGroupTreeAPI` (create child, 400 on cycle/depth/foreign parent/mode without parent, path/depth in reads, delete re-parents), `TestMonitoringGroupMembersVia`, `TestEffectiveRulesConflictAndOverrides`, `TestHostChecksDefinitionOrigin`, `TestRuleConflictsRoute`. Commit `feat(api): nested monitoring groups, origins and conflicts`.

## Task 7: MCP
**Files:** `internal/mcp/tools_monitoring.go`, its test. Read tools' descriptions name parent, path, depth, mode and via (R22). Commit `feat(mcp): describe nested monitoring groups`.

## Task 8: SPA
**Files:** `web/src/api/hooks/useChecks.ts`, `web/src/features/checks/{MonitoringGroupsPage,monitoringGroupColumns,GroupMembersDialog,RuleDialog,groupTree.ts}`, `web/src/features/hosts/{HostGroupsCard,EffectiveRulesPanel,HostChecksTable or HostChecksCard,HostDetailPage}.tsx`, `web/src/i18n/{en,de}/*.ts`, tests.
- Tree list (path-sorted rows, indentation, collapse), member count with direct hint; dialog "Parent group" (valid parents only) and "Membership" (folder default independent + empty hint); members dialog "via ‹child›"/"outside parent"; host page "Monitoring groups" card with paths; effective rules and host checks: origin path, "overrides ‹group›", conflict badge, "switched off by"; rule dialog conflict hosts.
**Tests:** `groupTree.test.ts`, page/dialog/card vitest cases. Commit `feat(web): nested monitoring groups`.

## Task 9: Docs
`docs/upgrades.md` (00168, skew: an older manager computes flat membership; vantage groups gain children's agents), backlog 4.1a/4.1b done. Commit `docs: backlog 4.1a and 4.1b done`.
