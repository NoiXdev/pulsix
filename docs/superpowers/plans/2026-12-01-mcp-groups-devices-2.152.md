# Assistant tools for monitoring-group membership and waiting devices (backlog 2.152) — implementation plan

**Goal:** the assistant endpoint gains three tools that write a monitoring group's manual entries (add, exclude, remove the entry) and three for devices waiting after a rollout link (list, approve, reject). Approving and rejecting is open to a **personal** assistant token whose member holds `devices.approve` (role or extra) and whose areas grant it, acting as that member; an organization assistant token never decides.

**Architecture:** every tool dispatches in-process to the REST route the GUI uses (`PUT/DELETE …/monitoring-groups/{id}/members/{host_id}`, `GET /rollout-devices`, `POST /rollout-devices/{hostId}/approve|reject`), so authorization (`requireOrg` with the token's areas), audit (the token as actor), the agent push and 3.137b's side effects stay the routes'. Two new areas carry the permissions. `extrasApply` lets a personal assistant token carry its member's extras under 3.137a's cap rule; `requirePersonCredential` lets it decide. The tool list and the personal token's area check learn about extras.

**Spec:** `docs/BACKLOG.md` row 2.152 (owner decisions 2026-12-01, widening 3.137b's owner decision 5). Builds on the assistant access spec (`docs/superpowers/specs/2026-11-16-assistant-access-design.md`), 3.137a (extras) and 4.1 (group entries).

## Global Constraints
- Layers per `CLAUDE.md`. No new service code: the tools are REST dispatches. No migration (areas are strings; `api_tokens.areas` and `personal_tokens.areas` have no CHECK on names).
- Tests: `go test -race -timeout 900s ./internal/{tenancy,personaltokens,mcp}/...`; `internal/api` with `-timeout 1800s -run`. `internal/e2e` is edited and compiled (`go vet`), not run here. SPA: vitest on touched files, `npm run lint`, `npx tsc --noEmit`, OpenAPI client regenerated.
- Review and run requests stay approvable by a person only: their routes are not touched.

## Rulings
- R1 **New area `monitoring.write`** = `monitoring.read`'s permissions plus `checks.write`, minimum role operator. It unlocks the three entry tools. — Areas are permission sets and tools accrue to them (inventory.write gained tools the same way); folding `checks.write` into `alerts.handle` would silently widen stored tokens. A later tool that edits checks belongs to this area. — If wrong: a rename before release.
- R2 **New area `devices.approve`** = `{devices.approve}`, personal-only (`tenancy.PersonalOnlyArea`): an organization token is refused it (422), and the organization token form does not offer it. — An organization token has no member to act as, so it could never decide; listing alone is not worth a confusing checkbox. — If wrong: an organization assistant cannot list waiting devices; opening it is one function.
- R3 **Personal assistant tokens carry the member's extras** (`extrasApply`: personal and kind API or assistant), under 3.137a's R12 cap rule; the area check still follows (an extra opens a route only when an area grants the permission too). The widening is general for the allow-list (only `devices.approve` today); a future extra still needs an area to reach an assistant. Organization tokens of both kinds still carry none. — If wrong: one condition.
- R4 **`requirePersonCredential` admits a personal assistant token**; organization API and assistant tokens stay refused with the same 403 (new wording names the personal assistant token). — Owner decision 2026-12-01.
- R5 **Personal token area check with extras:** an area is accepted when some live grant covers it: its cap covers the area, or the member's role plus their extras in that organization cover it while the cap does not narrow below the member's role. Extras are looked up only for an area the highest cap does not cover. — Without it a viewer holding the extra could never create the token the row promises. — If wrong: a viewer with the extra cannot hold the area (the "via extra" path dies).
- R6 **Tool listing considers extras.** `mcp.OrgAccess` gains `Extras`; the endpoint asks only for a personal token holding an area its effective role does not cover. A tool flagged `personal` (approve, reject) is never listed for an organization token. — No listed tool always answers 403 (spec rule 4).
- R7 **One tool per action** (`add_monitoring_group_host`, `exclude_monitoring_group_host`, `remove_monitoring_group_entry`), not one tool with a mode. — Mirrors the GUI's actions and keeps each description exact.
- R8 **`reject_device` is annotated destructive** (a third tool kind); since fix round 1 `delete_schedule` and `delete_trigger` too, every other write keeps the existing hint. — It deletes the host and cannot be undone.
- R9 **SPA:** two area lines under the grid ("Monitoring groups: change" and "Waiting devices: approve"); ticking `monitoring.write` ticks `monitoring.read`. The devices line shows in the personal token dialog only, enabled when the highest cap is operator or above, or a granted organization reports the extra at the member's own role (`GET /orgs/{org}`'s `extra_permissions`, the cache the app shares). EN/DE.
- R10 **e2e:** the per-area loop and the all-areas token skip personal-only areas; every_tool exercises the three entry tools. — The suite mints organization tokens.

## Review Focus
- An organization assistant token must never decide, even holding the area by a planted row: `TestDeviceApprovalCredentials` (api), `TestRequireOrgExtras/assistant_org_token`.
- A personal assistant token decides only with role-or-extra **and** the area: `TestDeviceApprovalCredentials` cases via role, via extra, without, areas without devices.approve; `TestRequireOrgExtras` personal assistant rows.
- Approving and rejecting keep 3.137b's effects and audit the token: `TestAssistantApprovesAndRejectsDevices` (mcp: monitoring on, host gone, audit rows name the token).
- The org token form must refuse the personal-only area: `TestCreateAssistantTokenValidation/personal-only area` and `TestPatchTokenValidation`.
- A capped personal token must not list or reach the decision tools: `TestToolsForDevicesFollowExtras`.
- The entry tools must push and audit like the route: `TestAssistantMonitoringGroupEntries`.

## Tasks
1. **tenancy:** `AreaMonitoringWrite`, `AreaDevicesApprove`, `PersonalOnlyArea`, `RoleWithExtrasAllowsArea`. Tests in `areas_test.go`, `extras_test.go` (replaces `TestNoAreaGrantsAGrantableExtra` with `TestOnlyAPersonalOnlyAreaGrantsAnExtra`).
2. **api authz + rollout + tokens:** `extrasApply`, `requirePersonCredential`, `validateTokenAreas` refusing personal-only areas, areas doc string, `mcpAccess.Extras`. Tests: `TestExtrasApply`, `TestRequireOrgExtras`, `TestDeviceApprovalCredentials`, `TestCreateAssistantTokenValidation/personal-only area` and `TestPatchTokenValidation`.
3. **personaltokens:** `Members.HasExtraPermission`, grant-aware `checkAreas`. Tests: `TestAssistantAreaViaExtra`, `TestUpdateRevalidatesAnAreaHeldViaExtra`, and `TestPersonalAssistantTokenHoldsDevicesViaExtra` (api).
4. **mcp:** `toolDef.personal`, destructive kind, `OrgAccess.Extras`, `tools_groups.go`, `tools_devices.go`, registry. Tests: `TestAssistantMonitoringGroupEntries`, `TestMonitoringWriteListsEntryTools`, `TestAssistantApprovesAndRejectsDevices`, `TestToolsForDevicesFollowExtras`, sweep/registry pins.
5. **SPA:** `areas.ts`, `AreaGrid`, `PersonalTokenDialog`, i18n, regenerated client. Tests: `areas.test.ts`, the dialog test.
6. **e2e + docs:** e2e edits; `docs/upgrades.md`; backlog row done.
