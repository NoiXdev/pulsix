# Turn an organization's repository into a shared one (backlog 2.149) — implementation plan

**Goal:** close backlog row 2.149 (`grep -nE "^\| 2\.149 " docs/BACKLOG.md`). An instance admin turns an organization's own repository into a shared repository (2.90) without repointing anything, and turns a shared repository back into one organization's own while no other organization uses it.

**Architecture:** migration 00149 adds `shared_repos.origin_org_id`. `internal/shared` gains a `Converter` (`convert.go`: types, pure rules, the two directions and their previews) over a small `ConversionStore` of locking primitives (`convert_store_sql.go`, queries in `internal/db/queries/shared_convert.sql`), all run in one instance transaction (`db.WithInstanceTx`). `internal/api/shared_convert_handlers.go` adds four instance-admin routes beside `/api/v1/admin/repos/definitions`. SPA: a *Make shared…* row action on the organization's repository list and a *Make organization-only…* row action on the instance shared-repositories list, each with a confirmation dialog that loads a preview.

**Spec:** the backlog row, the owner's decisions of 2026-11-28 (in the rulings below as O1–O4) and the 2.90 design doc (`docs/superpowers/specs/2026-10-20-v0.2f-installation-owned-resources-design.md`).

## Global Constraints
- Layers per `CLAUDE.md`: handlers decode, call `Converter`, encode; `Converter` holds the rules and no SQL; the store holds SQL only. Unit tests use a fake store; integration tests use `internal/db/testdb`.
- Migration 00149 is additive. The backup fixture row of `shared_repos` sets the new column; run `go test -race -timeout 900s ./internal/backup/...`.
- No exact time compares. Tests never dial a git host (no sync runs here at all).
- Organization names appear only in instance-admin responses (`mapSharedErr`'s rule).
- OpenAPI client regenerated with `web/scripts/api-gen.sh`; EN and DE strings; no data fetching in `web/src/ui`.

## Rulings
- **O1 Forward ("Make shared") is instance-admin only**; it creates the definition from the row's name, URL, branch and subpath; the row becomes the origin organization's projection with the same id and keeps its credential; every other organization gets an ordinary projection without a credential. — Owner decision.
- **O2 Reverse ("Make organization-only") is allowed only while no other organization uses the repository**; unused projections are removed; the refusal names the organizations that use it. — Owner decision.
- **O3 Both directions are audited.** — Owner decision.
- **O4 Templates on the repository stay the organization's own; sharing them is not offered.** — Owner decision.
- **R1 Another organization's own repository with the same name: the conversion is refused**, naming the organizations (409, `*NameCollisionError`). — Why: controller ruling says apply 2.90's existing name rule, and 2.90 decision 7 refuses rather than renames ("a silently renamed resource is one the provider cannot refer to in writing"). Nothing in the other organization is touched. — Cost if wrong: the admin renames one repository first; a later item can add a rename-on-convert option.
- **R2 Another organization's own repository with the same URL is not touched**; it keeps its repository and also gets the projection. The preview lists those organizations as information only. "Same URL" compares the host (case-insensitive, port included) and the path, ignoring the scheme, user info, a trailing `/` and a trailing `.git`, so the https and the scp-style (`git@host:path`) address of one repository match. (Controller ruling, owner to confirm.) — Cost if wrong: an information line shows too many or too few organizations; nothing is changed by it.
- **R3 Origin is recorded** in `shared_repos.origin_org_id` (nullable, `ON DELETE SET NULL`), set only by "Make shared". Definitions created as shared, and definitions whose origin organization was deleted, have no origin.
- **R4 The reverse takes a target organization**, defaulting to the origin. The rule is one rule: the repository goes to the chosen organization, allowed only while no *other* organization uses it. For a definition without origin the admin picks the organization in the dialog (no default). An admin may also pick an organization other than the origin (for example the only organization that still uses it). — Why: the owner allowed "let the admin pick an org that has no usage elsewhere"; one rule covers both cases and needs no second code path. — Cost if wrong: refusing a non-origin target is one check in `Converter.Unshare`.
- **R5 "Uses" means**: a playbook registered on the projection, a job template on such a playbook, a schedule or run of such a template, or a webhook trigger on the projection or on such a template. A registered playbook counts (the owner's list reaches through it, and its foreign key has no cascade). A credential, vault identities, sync history and the synced files do **not** count; they go with the removed projection (the credential itself stays in that organization's credential store). The preview lists organizations whose projection has a credential or vault identity configured, as information. — Cost if wrong: one more EXISTS in `LockProjectionUsage`.
- **R6 A job template definition (2.90) that resolves against the shared repository blocks the reverse** (plain `ErrInUse` naming the template definition), because its projections in every organization would lose their repository. — Cost if wrong: none; the admin deletes or repoints that definition first, the same rule as deleting the definition.
- **R7 Playbooks, sync state and files cache:** the origin row keeps its id, so its playbooks, last sync, sync error, git server key pin, variable sources (`repo_var_sources`, `repo_playbook_sources`) and the workers' checkouts keyed by repository id stay as they are. New projections start unsynced, like any projection created by 2.90; nothing is synced automatically. The reverse keeps all of that on the target row; removed projections lose theirs by the existing cascades.
- **R8 Webhook triggers** on the origin repository stay (same id). After the change they sync the organization's projection, which is the same repository.
- **R9 Vault identities** (`git_repo_vault_credentials`) stay on the origin row: in 2.90 they belong to the projection, so they remain that organization's own.
- **R10 Refusals before anything is written:** a repository that is already a projection (409 `ErrAlreadyShared`); a URL with embedded credentials (400; sharing it would hand the secret to every organization — remove it from the URL first); a subpath `repos.CanonicalSubpath` refuses (400); a definition name already taken (409 `ErrNameTaken`).
- **R11 Concurrency:** each direction is one instance transaction. Forward locks the origin row `FOR UPDATE` and re-checks it is not a projection, so a second admin's conversion gets 409; a sync finishing meanwhile waits for the lock and then writes to the same row (same id). The definition name's unique key catches two different repositories with the same name converted at once. Reverse locks the definition row `FOR UPDATE` (serializes against a definition edit or delete, which then report not found) and every projection row `FOR UPDATE` before the usage check, which blocks a concurrent playbook or trigger insert on any projection (their foreign key takes a key-share lock) until the decision commits. The preview runs the same reads without writing. — Known, inherited from 2.90 and not changed here: an organization created concurrently with a conversion can miss the new projection (forward) or fail its creation on the vanished definition (reverse), the same windows `CreateWithProjections` and `DeleteWithProjections` have.
- **R12 Audit:** forward is `shareOrgRepo`, reverse is `unshareRepoDefinition`, object type `shared_repo`, object id the definition id. The event is scoped to the organization whose repository changed hands (origin, or target), so that organization's activity log shows it; the summary names only the repository; meta carries `repo_id`. No other organization's name or count is recorded in it.
- **R13 Mixed versions:** the column is nullable and the generated queries list columns explicitly, so an older manager still running during a rolling upgrade reads and writes `shared_repos` as before and leaves the origin empty on a definition it creates. It has no conversion routes. A conversion done by a new manager is fully visible to an old one: the projection marker (`shared_repo_id`) predates this item. No proto change.
- **R14 No assistant (MCP) tool**: the shared-repository admin has none.

### Fix round 1 (review of 2026-11-28, coordinator rulings)
- **R11a An organization's edit or delete that read the row before "Make shared" committed is refused** exactly like one on an already shared repository: `DeleteRepo` skips projections in SQL (`AND shared_repo_id IS NULL`, and zero rows on a row that is now a projection is the projection refusal), and `repos.Service.Update` locks the row (`GetForUpdate`) inside its transaction and judges the shared-field refusal on the locked row. Pinned by `internal/repos/share_race_test.go`, which holds the conversion's transaction open.
- **R11b "Make organization-only" locks first and checks after**, in a second statement (2.90's `DeleteWithProjections` shape): the definition row, then every projection (`ListProjectedReposForUpdate`), then `ProjectionUsage` without a lock, whose fresh snapshot sees a trigger whose insert committed while the lock was awaited. Pinned by `TestUnshareSeesATriggerCommittedWhileItWaitedForTheLock`.
- **R11c Both previews only read and take no lock.** The run check runs only where a template exists (it is only a reason label; a template already blocks) and uses `jobs_org_template_idx` (`jobs (org_id, template_id) WHERE template_id IS NOT NULL`), added to migration 00149 because no existing index covers it.
- **R15 Every organization that loses its copy gets an event in its own activity log** (coordinator ruling, finding 4): action `POST unshareRepoDefinition`, object the definition, summary naming the repository and that an instance administrator made it organization-only; no other organization is named.
- **R16 The "Make shared" confirmation says the address, branch and subpath become visible to every organization, and the credential does not.**

## Review Focus
- A converted row keeps id, credential, vault identities, playbooks and triggers (`TestShareKeepsTheRowAndItsBindings`).
- Other organizations get projections without a credential; a same-URL repository is untouched and still there (`TestShareProjectsIntoOtherOrgsAndLeavesSameURLRepos`).
- Same-name repository elsewhere refuses and writes nothing (`TestShareRefusesANameTakenElsewhere`).
- Already shared, URL with credentials: refused (`TestConverterShareRefusals`, table-driven).
- Reverse refused while another organization has a playbook/template/schedule/trigger, naming every such organization with reasons; nothing removed (`TestUnshareRefusedWhileAnotherOrgUsesIt`).
- Reverse allowed when only visible or configured: other projections and their vault bindings gone, target row back to ordinary with the same id (`TestUnshareRemovesUnusedProjections`).
- Reverse refused by a template definition (`TestUnshareRefusedByATemplateDefinition`).
- Usage check ignores the target organization's own usage (`TestUsageBlockersSkipTheTarget`).
- Same-URL normalisation (`TestSameRepoURL`).
- Every new route is instance-admin only, per verb (`TestRepoConversionRoutesRequireInstanceAdmin`); end to end through HTTP with audit rows (`TestShareAndUnshareThroughTheAPI`).
- SPA: the action shows only for an instance admin on a non-projection; confirm disabled while the preview names a blocker (`MakeSharedDialog.test.tsx`, `MakeOrgOnlyDialog.test.tsx`).

## Task 1: Migration and store primitives
**Files:** `internal/db/migrations/00149_shared_repo_origin.sql`, `internal/db/queries/shared_convert.sql`, regenerated `internal/db/gen`, `internal/shared/convert_store_sql.go`, `internal/shared/convert_store_sql_test.go`, `internal/shared/definition.go` (`RepoDefinition.OriginOrgID`), `internal/shared/store_sql.go` (`toDefinition`), `internal/backup/fixture_test.go`.
- `ConversionStore`: `InInstanceTx`, `LockOrgRepo`, `ListOtherRepos`, `ListOrganizationIDs`, `CreateDefinitionFrom`, `LinkProjection`, `ProjectIntoOrgs`, `LockDefinition`, `DefinitionTemplateNames`, `LockProjectionUsage`, `DeleteProjection`, `UnlinkProjection`, `DeleteDefinition`.
- [x] Landed together with Task 2 in `feat(shared): make an organization's repository shared and back` (the store implements the Converter's interface).

## Task 2: Converter
**Files:** `internal/shared/convert.go`, `internal/shared/convert_test.go` (pure helpers and a fake store), integration tests in `convert_store_sql_test.go` through the real store.
- `PreviewShare(ctx, orgID, repoID) (SharePreview, error)`, `Share(ctx, orgID, repoID) (RepoDefinition, error)`, `PreviewUnshare(ctx, defID) (UnsharePreview, error)`, `Unshare(ctx, defID, targetOrg) (UnshareResult, error)`; `SameRepoURL`, `UsageBlockers`, `ProjectionUsage.Reasons`; `ErrAlreadyShared`, `*UsedElsewhereError`.
- [x] Commit `feat(shared): make an organization's repository shared and back`.

## Task 3: API
**Files:** `internal/api/shared_convert_handlers.go`, `internal/api/shared_handlers.go` (`origin_org_id` on the DTO, `mapSharedErr` cases), `internal/api/api.go` + `internal/app/app.go` + `internal/api/apitest/apitest.go` (wiring), `internal/api/shared_convert_handlers_test.go`.
- `GET /api/v1/admin/repos/definitions/share-preview?org_id&repo_id`, `POST /api/v1/admin/repos/definitions/share` `{org_id, repo_id}` (201), `GET /api/v1/admin/repos/definitions/{id}/unshare-preview`, `POST /api/v1/admin/repos/definitions/{id}/unshare` `{org_id}`.
- [x] Commit `feat(api): instance-admin routes to make a repository shared and organization-only`.

## Task 4: SPA
**Files:** `web/src/api/schema.d.ts` (generated), `web/src/api/types.ts`, `web/src/api/hooks/useSharedRepoDefinitions.ts`, `web/src/features/repos/{MakeSharedDialog.tsx,useRepoListActions.tsx,ReposPage.tsx}`, `web/src/features/instance/shared/{MakeOrgOnlyDialog.tsx,SharedReposPage.tsx,useSharedRowActions.ts}`, `web/src/i18n/{en,de}/{repos.ts,instance.ts}` and tests.
- [x] Commit `feat(web): make a repository shared or organization-only`.

## Task 5: Docs
- [x] Backlog 2.149 → done; `docs/upgrades.md` entry for 00149. Commit `docs: backlog 2.149 done`.
