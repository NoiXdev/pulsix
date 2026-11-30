# Personal notifications, plan 4: the organization and installation defaults pages (backlog 4.44d) — implementation plan

**Goal:** plan 4 of the approved spec `docs/superpowers/specs/2026-11-30-personal-notifications-design.md`: the matrix of layers 1 and 2 (installation default, organization default) gets a page each. Org admins set the organization's defaults (on, off, inherit from the installation); instance administrators set the installation's (on, off). Every cell shows what it resolves to and where that comes from. Defaults only: every person may still override every cell (spec, *my call* on layer 2; no forcing, non-goal).

**Architecture:** no new table and no migration — plan 1 (4.44a) stores both layers in `personal_notify_prefs`, resolves them in `notifyprefs.Prefs.Effective` and seeds the installation layer at manager start; `Service.SetOrgDefault`/`SetInstallationDefault` exist. This plan adds:
- `notifyprefs.Service.Defaults(ctx, org)`: the defaults matrix of one organization (org ≠ Nil) or the installation (org = Nil), from one new query reading only the installation and that organization's default rows; effective values come from the unchanged resolver.
- REST: `GET`/`PUT /api/v1/orgs/{org}/settings/notification-defaults` and `GET`/`PUT /api/v1/admin/settings/notification-defaults`, one cell per PUT, returning the whole matrix; PUTs audited.
- SPA: `features/notifydefaults` (a shared matrix component and two pages), hooks in `api/hooks/useNotificationDefaults.ts`, two settings routes and nav entries, EN/DE.

**Spec:** the spec's "Layers" 1–2 and "Defaults after the upgrade"; plan 1 `docs/superpowers/plans/2026-11-30-personal-notifications-4.44a.md` (R2, R4, R5). Neighbours: the instance language page (`/admin/settings/locale`, 1.41) and the org job settings (`/orgs/{org}/settings/jobs`, 2.44).

## Global Constraints
- Layers per `CLAUDE.md`; the handler maps, the service decides, the store reads.
- No migration; no new table (so no backup fixture); the resolver's precedence is not touched (plan 2 edits delivery in parallel).
- Tests: `go test -race -timeout 900s ./internal/notifyprefs/...`, `./internal/api/...` with `-timeout 1800s -run`. No exact time compares.
- sqlc via `make sqlc`, the client via `scripts/api-gen.sh`. SPA: EN/DE, no data fetching in `web/src/ui`.

## Rulings
- **R1 Read with `org.settings.read`, write with `org.manage`.** Every member may open the page (read-only, like Settings > General's cards for a viewer); only an admin changes it. — Why: members already see the organization default as the source on their own page, so the values are no secret; `org.manage` is the bar for organization-wide policy. — Cost if wrong: one constant per route.
- **R2 The installation routes are instance administrator, interactive session only** (`requireInstanceAdmin`), under `/api/v1/admin/settings/`, like the language and mail settings. — Cost if wrong: none.
- **R3 All seven events on both pages,** whatever the admin's own role: a default applies to every member, and each member is offered only the rows their role allows (plan 1's R11 stays the filter). — Cost if wrong: a filter.
- **R4 Columns follow plan 1's `available` flag** (R4 there): the service's delivery kinds decide which columns are shown and settable on all three pages, so plan 2 turning e-mail on (adding `KindEmail` to `notifyprefs.NewService` in `app.go`) shows the e-mail column here too, and push stays hidden until plan 3. A PUT of an unavailable kind is a 422. No new shared helper: each page filters `kinds` by `available`. — Why: one switch for all pages; showing a column that delivers nothing would invite settings that do nothing. — Cost if wrong: render the flag.
- **R5 The organization cell is on, off or inherit; the installation cell is on or off.** The base layer has no inherit (plan 1 seeds it complete; a missing row reads as the built-in default, `notifyprefs.Default`). An `inherit` PUT on the installation is a 422. — Cost if wrong: none.
- **R6 "What it resolves to"** is `Prefs.Effective(uuid.Nil, org, nil, cell)` over the installation and that organization's rows only: the organization default, else the installation's, else the built-in default, with its layer (`org` or `installation`). It is what a member who set nothing gets. — Cost if wrong: one label.
- **R7 One cell per PUT, every successful PUT audited** (`updateNotificationDefault` with the org; `updateInstallationNotificationDefault` without), summary "set the notification default for <event> (<kind>) to <value>"; a PUT that changes nothing is skipped in the audit (`skipAudit`). Unlike the person's own matrix (plan 1 R17), these decide for others. — Cost if wrong: an audit row.
- **R8 Tokens:** the org route takes the usual org-scoped credentials (personal and organization tokens with `org.manage`), like 2.44's settings; the installation route takes a session only. — Cost if wrong: one gate.
- **R9 No assistant (MCP) tools:** the organization settings have none. — Cost if wrong: a later item.
- **R10 Navigation:** "Notification defaults" under Settings > Organization (every member), "Notification defaults" under Settings > Instance (instance administrators). Both pages say that each person can still choose otherwise. — Cost if wrong: a label.

## Review Focus
- A default is not forced: a person's own cell still wins over it (`TestDefaultsDoNotOverrideThePerson`, notifyprefs SQL test).
- An org default resolves over the installation and inherit falls back (`TestDefaultsView`, unit table).
- Permission: a viewer reads, cannot write (403); another organization's admin cannot read (403, requireOrg's non-member answer); a non-admin cannot reach the installation routes (403); a token cannot reach the installation routes (`TestNotificationDefaultsRoutes`, `TestInstallationNotificationDefaultsRoutes`).
- Catalogue validation: unknown event, unknown value, an unavailable kind, `inherit` at the installation → 422 (same tests).
- Audit: one event per change, none for a no-op (same tests).
- SPA: read-only for a non-admin, e-mail and push hidden while unavailable, a change sends the cell (`OrgNotificationDefaultsPage.test.tsx`, `InstanceNotificationDefaultsPage.test.tsx`).

## Task 1: service and store
**Files:** `internal/db/queries/personal_notify.sql` (`ListPersonalNotifyDefaults`), sqlc output, `internal/notifyprefs/{defaults.go,defaults_test.go,store_sql.go,store_sql_test.go}`.
- `Store.Defaults(ctx, org) ([]Rule, error)`; `Service.Defaults(ctx, org) (DefaultsView, error)` with `DefaultsView{Kinds []KindInfo; Events []Event; Cells []CellView}`; `Service.PutDefault(ctx, org, cell, value) (changed bool, error)` beside plan 1's unchanged `SetOrgDefault`/`SetInstallationDefault` (service.go keeps its shape for plan 2).
- Tests: `TestDefaultsView`, `TestPutDefault`, `TestSQLDefaultsReadOnlyTheLayers`, `TestSQLDefaultsUnderAnOrgScope`, `TestDefaultsDoNotOverrideThePerson`.
- Commit `feat(notifyprefs): the organization and installation defaults matrix`.

## Task 2: API
**Files:** `internal/api/{notify_defaults_handlers.go,notify_defaults_routes_test.go}`, `internal/api/api.go`.
- Tests: `TestNotificationDefaultsRoutes`, `TestInstallationNotificationDefaultsRoutes`.
- Commit `feat(api): organization and installation notification defaults`.

## Task 3: SPA
**Files:** `web/src/api/schema.d.ts` (generated), `web/src/api/hooks/useNotificationDefaults.ts`, `web/src/features/notifydefaults/{DefaultsMatrix.tsx,OrgNotificationDefaultsPage.tsx,InstanceNotificationDefaultsPage.tsx}` + tests, `web/src/routes/settingsRoutes.tsx`, `web/src/ui/shell-nav.tsx`, i18n EN/DE.
- Commit `feat(web): organization and installation notification defaults pages`.

## Task 4: docs
- Backlog 4.44d done; 4.44's note. Commit `docs: backlog 4.44d done`.

## Notes from the build
- **R11 (new) The defaults are read in an instance transaction** (`SQLStore.Defaults` under `db.WithInstanceTx`): the organization's route runs bound to the organization, where row-level security hides the installation rows (no `org_id`), so the page showed the built-in defaults instead of the installation's. The query names the organization itself; authorization is `requireOrg`'s. Pinned by `TestSQLDefaultsUnderAnOrgScope` and the API test's "the organization's page inherits the new installation value". The person's page (4.44a) and the notifier run unscoped and were not affected.
- The labels for events, kinds and values are 4.44a's (`t.inbox.settings`); the page's own texts are a separate catalogue (`notifyDefaults`), so plan 2's edits to the inbox catalogue do not collide.
- A saved default refreshes the cached personal matrix (the person's page shows defaults as the inherited source); an installation change also refreshes cached organization defaults.
- Breadcrumb labels for both paths (`t.shell.crumbs`).

## Fix round 1 (review of 2026-11-30)
- **R11 superseded (findings 1, 2): a read-only installation policy, no instance transaction.** Migration 00157 adds `installation_defaults_read ON personal_notify_prefs FOR SELECT USING (layer = 'installation')`, so every scope reads the installation rows and nothing else; `SQLStore.Defaults` runs in the caller's scope again, and the organization's rows stay behind the org_isolation pair (a widened query would still not leak another organization's rows on the org route). — Why: `WithInstanceTx` is documented for tables without an organization; an additive SELECT policy is narrower than an exception to that contract and keeps RLS guarding the org layer. Writing installation rows still needs an unscoped session; person rows (also without an organization) stay hidden. — Cost if wrong: a dropped policy. Pinned by `TestSQLStoreDefaultsReadsOnlyTheTwoLayers` (scoped, unscoped and installation reads return only installation and the asked organization's rows; it fails when the query is widened, checked), `TestInstallationNotifyDefaultsAreReadableInEveryScope` (internal/db: visible rows under a scope, no scoped write) and `TestSQLDefaultsUnderAnOrgScope`.
- **R12 (finding 5) Writing the built-in value over a missing installation row is a no-op:** no row, no audit entry (`TestPutDefault`, `TestInstallationNotificationDefaultsRoutes`).
- **Finding 3:** API tests for an unknown key (422 on both routes), personal and organization tokens on the installation GET and PUT (refused, row unchanged), and an organization admin's PUT to another organization (refused, no row, no audit event).
- **Finding 6:** the organization page guards the organization read too, so a failure shows an error, not a spinner. **Finding 7:** the German `sources` and `offeredTo` maps are type-checked against the English keys (casts removed; a missing key fails `tsc`, checked).
- **R13 (controller ruling) An e-mail default is allowed and said plainly:** while the e-mail column is shown, both pages say that turning e-mail on there sends mail to everyone who has not chosen otherwise (EN/DE), so the hint appears once the e-mail plan marks the kind delivered.
