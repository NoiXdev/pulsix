# Per-member extra permissions (backlog 3.137a) — implementation plan

**Goal:** goal 1 of the agent rollout link spec: a membership keeps its role and can carry extra permissions on top. The only grantable extra is `devices.approve`. `requireOrg` honours role or extra, for signed-in sessions and the member's personal API tokens only.

**Architecture:** a new org-scoped table `org_member_permissions` (one row per member and permission) that cascades with its membership. `tenancy` owns the allow-list (`extras.go`), the set operation (`Service.SetExtraPermissions`) and the check (`Service.HasExtraPermission`). `requireOrg` asks for an extra only after the role refused, only for a permission on the allow-list, and only when the credential carries extras (`extrasApply`). The member DTO lists `extra_permissions`. `PUT /orgs/{org}/members/{userId}/extra-permissions` replaces the set and is audited. The SPA member page gets an "Extra permissions" card.

**Spec:** `docs/superpowers/specs/2026-11-28-agent-rollout-link-design.md`, goals 1 and 7, owner decision 5, security notes ("Per-member extras"). Plan 1 of 5.

## Global Constraints
- Layers per `CLAUDE.md`: handler → `tenancy.Service` → `tenancy.Store` (sqlc). Handlers never touch `gen`.
- Migration 00150, additive (a new table). It gets the RLS pair with `FORCE` and a composite FK to `org_memberships (org_id, user_id)`. A backup fixture row is needed, so the `internal/backup` tests run.
- Tests: `go test -race -timeout 900s ./internal/{tenancy,backup,db}/...`; `internal/api` with `-timeout 1800s -run`. SPA: vitest on the touched files, `npm run lint`, `npx tsc --noEmit`. `golangci-lint run`, `gofmt -s -l`.
- OpenAPI client regenerated with `web/scripts/api-gen.sh`; sqlc with `make sqlc`.

## Rulings
- R1 **A table, not an array column.** `org_member_permissions (org_id, user_id, permission, created_at)`, PK `(org_id, user_id, permission)`, FK `(org_id, user_id) → org_memberships ON DELETE CASCADE`. — The cascade is what removes extras with the member, the PK makes a duplicate impossible, and `GetMembership`'s `SELECT *` row stays as it is. — If wrong: one later migration folds it into a column; nothing outside `tenancy` sees the shape.
- R2 **`devices.approve` has minimum role operator**, the bar of `hosts.write`. The dispatch assumed `hosts.write` sits at admin; it sits at operator. — Spec goal 7 lets `hosts.write` by role approve, so the same bar keeps "approves by role" and "holds `devices.approve` by role" the same set. Confirmed by the coordinator on 2026-11-30. — If wrong: one matrix line.
- R3 **The allow-list is `grantableExtras` in `tenancy/extras.go`.** A later item adds a permission by listing it there, plus its label in the SPA. A stored permission that is not on the list grants nothing and is not shown, so it fails closed. The table has no CHECK on the name, so a new grantable permission needs no migration. — If wrong: a CHECK can be added later.
- R4 **Which credentials carry extras** (owner decision 5): a cookie session and a personal API token, yes. An organization token or any assistant token, organization or personal, no. A personal token's grant cap is governed by R12. No area grants `devices.approve` (pinned by a test). — If wrong: `extrasApply` is one function.
- R5 **Extras cost nothing on existing routes.** `requireOrg` looks an extra up only after `tenancy.Allows` refused, and only for a permission on the allow-list. An extra satisfies exactly the permission it names, never a neighbour. — If wrong: an extra query per refused request.
- R6 **One route replaces the set:** `PUT /api/v1/orgs/{org}/members/{userId}/extra-permissions` with body `{extra_permissions: [...]}`. It answers with the stored set. Like a role change, it needs an interactive session and `members.manage`. The array's enum is the allow-list, so an unknown name is a 422. Duplicates collapse. — If wrong: an additive route.
- R7 **A granter grants only what their own effective role holds.** Today `members.manage` (admin) already holds `devices.approve` (operator), so this only binds future, higher-bar extras. Revoking is always allowed. — If wrong: one check.
- R8 **Audit:** one `setMemberExtraPermissions` event on object `member`, summary "granted devices.approve", "revoked devices.approve" or both, plus `granted` and `revoked` in meta. A request that changes nothing is skipped. The store computes the diff in the same statement that writes it, so concurrent writes cannot misreport. — If wrong: summary text only.
- R9 **Removing a member removes their extras** through the cascade, and rejoining starts with none. Extras on an owner are allowed and harmless (R7 does not apply to revoking). — If wrong: nothing breaks.
- R10 **SPA:** an "Extra permissions" card on the member page, with one checkbox per allow-list entry, its label and a help line, and its own save bar. It is read-only without `members.manage`. The members list shows a `+n` marker next to the role when a member has extras; its accessible name spells them out. `devices.approve` joins the SPA role mirror for plan 3. — If wrong: presentational.
- R11 **No assistant tool.** There is no member tool in `internal/mcp` today, so there is nothing to extend.
- R12 **A personal token's cap keeps narrowing** (the coordinator's ruling, 2026-11-30, replacing the first build's "whatever its cap"). A personal API token carries the member's extras only while its grant does not cap it below the member's own role. A token capped at viewer for an operator member carries none. `extrasApply(ts, hasToken, member, effective)` checks `tenancy.Lower(member, effective) == member`, so an unknown cap also fails closed. — It keeps the rule that a token only ever narrows what its owner can do: a capped token is not meant to act at the member's full strength, and the extras belong to that strength. — If wrong: one condition.

## Review Focus
- An org token or an assistant token of a member who holds the extra must stay refused: `TestRequireOrgExtras/org_token`, `/assistant_org_token`, `/personal_assistant_token`.
- A personal token capped below the member's role must carry no extras: `TestExtrasApply/personal_api_token_capped_below_the_role`, `TestRequireOrgExtras/operator's_personal_token_capped_below_the_role`.
- An extra must not open a different permission: `TestRequireOrgExtras/extra_does_not_open_hosts.write` and `/extra_does_not_open_agents.write`, `TestHasExtraPermissionOnlyAsksForGrantable`.
- Removing a member must take the extras with it, and rejoining must not revive them: `TestSQLStoreExtrasCascadeWithMembership`.
- An admin must not grant an extra above their own role (future-proofing): `TestSetExtraPermissionsRefusesAboveActorRole`.
- A non-interactive caller cannot set extras: `TestSetMemberExtrasRequiresInteractiveSession`.

## Tasks
1. **tenancy: permission, allow-list, decision.** `roles.go`: `PermDevicesApprove = "devices.approve"` → operator. `extras.go`: `GrantableExtras()`, `Grantable(p)`. Tests: `TestGrantableExtras`, `TestNoAreaGrantsAGrantableExtra`, `TestGrantableExtrasAreInTheMatrix`, and the matrix row in `roles_test.go`.
2. **Migration 00150, queries, store.** `org_member_permissions` with RLS and FK. Queries: `ReplaceMemberPermissions` (diff rows), `HasMemberPermission`, and `ListMembers` with `extra_permissions`. Store methods `ReplaceExtraPermissions`, `HasExtraPermission`; `Member.ExtraPermissions`. Backup fixture row. Tests: `TestSQLStoreExtraPermissions`, `TestSQLStoreExtrasCascadeWithMembership`, and the backup round trip.
3. **Service.** `SetExtraPermissions(ctx, orgID, actorRole, target, perms) (granted, revoked, now []Permission, err)` and `HasExtraPermission`. Tests are table-driven with the fake store: unknown permission → `ErrInvalidInput`; not a member → `ErrNotFound`; above the actor's role → `ErrForbidden`; dedupe.
4. **requireOrg.** `extrasApply(ts, hasToken)`; consult `deps.Tenancy.HasExtraPermission` when the role refused. Tests: `TestExtrasApply` (pure), and `TestRequireOrgExtras` (an internal test on the test database, with tokens resolved through `auth.BearerMiddleware`).
5. **API.** `memberDTO.ExtraPermissions`; the PUT route with `withAudit`. Tests in `member_handlers_test.go`: list shows extras; set grants and revokes with an audit event; 422 on an unknown name; 403 for an operator; a bearer token is refused; nothing changed → no event. Regenerate the OpenAPI client.
6. **SPA.** `useSetMemberExtras`, the `MemberExtras` card, the list marker, EN/DE strings, and `devices.approve` in `lib/roles.ts`. Tests: `MemberPage.test.tsx` (shows, saves, read-only), and `MembersPage.list.test.tsx` (marker).
7. **Docs.** Backlog row 3.137a done; 3.137 → planned with a note; `docs/upgrades.md` paragraph.
