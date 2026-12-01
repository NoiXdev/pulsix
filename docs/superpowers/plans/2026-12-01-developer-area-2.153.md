# Developer area: the API explorer and an assistant tool catalogue (backlog 2.153) — implementation plan

**Goal:** a **Developer** entry in the organization sidebar opens a page with two tabs. **API** points to the existing API explorer (1.8) and the OpenAPI document. **MCP** is a catalogue of every assistant tool, generated at runtime from the MCP registry: name, title, description, read/write/destructive hints, the token area that unlocks it, the area's permissions and minimum role, the extra permission that can stand in, personal-token-only marks and the input fields; plus whether the organization's assistant switch is on, the endpoint URLs and where to create an assistant token. Every member sees it; tools the member's role cannot use are marked, not hidden. EN/DE.

**Architecture:** `internal/mcp/catalogue.go` registers every `registry()` tool on a throwaway SDK server, lists them over an in-memory session and captures the server-side `tools/list` result with a receiving middleware (so each input schema is the `*jsonschema.Schema` the SDK sends, field order intact), then returns them in registry order with the area facts from `tenancy`. `GET /api/v1/orgs/{org}/assistant/tools` (org.settings.read) wraps it with the switch state and the caller's role and extras; the handler only authorizes, calls, maps. SPA: `web/src/api/hooks/useAssistantTools.ts` → `web/src/features/developer/*` → existing `ui` pieces.

**Spec:** `docs/BACKLOG.md` row 2.153 (owner decision 2026-12-01, "both in one area"). Builds on 1.8 / 3.91 (explorer and its link), 1.29 / 7.15 (headers, gate), the assistant access spec (`docs/superpowers/specs/2026-11-16-assistant-access-design.md`) and 2.152 (personal-only areas, extras).

## Global Constraints
- Layers per `CLAUDE.md`; no package-level state (the catalogue is built per call). No migration, no protocol change.
- The explorer's headers (`explorerCSP`, `X-Frame-Options: DENY`) and its MFA gate are not touched.
- Tests: `go test -race -timeout 900s ./internal/{mcp,tenancy}/...`; `internal/api` with `-timeout 1800s -run`. SPA: vitest on touched files, `npm run lint`, `npx tsc --noEmit`, client regenerated with `scripts/api-gen.sh`.

## Rulings
- R1 **API tab is a link card, not an iframe.** It opens `/api/explorer` (and `/api/openapi.json`) in a new tab. — Embedding needs `frame-ancestors 'self'` and `X-Frame-Options: SAMEORIGIN` on a page that loads a CDN viewer and carries a live request console with the session cookie; that widens 1.29's policy for a convenience a new tab gives too. — If wrong: one more click; embedding later is a header change on exactly `/api/explorer`.
- R2 **The account-menu link keeps pointing at the explorer.** — The account menu also shows in the personal area of a person without an organization, where the org-scoped Developer page cannot open; the explorer link works everywhere. — If wrong: two entry points to the explorer, which is harmless.
- R3 **Generate through the SDK, never a second table.** The catalogue is what `tools/list` would send for a token holding every area, captured server-side, ordered as `registry()`. `TestCatalogueListsEveryRegistryTool` fails when a tool is in the registry but not in the catalogue. — Duplicated metadata drifts. — If wrong: a few milliseconds per page view (about 60 schemas); a cache would be package state.
- R4 **Endpoint `GET /api/v1/orgs/{org}/assistant/tools`, permission org.settings.read** (every member, the bar the assistant switch is read at). It answers `assistant_enabled`, `role`, the endpoint paths and the tools, each with `available` (the caller's role plus the extras this credential carries, `callerExtras`, cover the tool's area). — If wrong: one permission constant.
- R5 **Per tool facts:** `area`, `permissions` (the area's), `minimum_role` (lowest role covering the area, new `tenancy.MinimumRole`), `extra_permissions` (the area's grantable permissions, so "or as an extra permission"), `personal_only` (the tool acts as the member, or its area is personal-only). — Exactly what decides whether an assistant sees the tool (`allowedFor`).
- R6 **Endpoint URLs:** the server answers paths (`/api/mcp`, `/api/mcp/o/{org}`); the SPA prefixes the browser origin, as the connect guide does. — The browser's origin is what the member reaches Pulsix at.
- R7 **Route `/o/$org/developer`, `?tab=mcp`** (API is the default and stays out of the URL), sidebar entry above Settings, shown to every member.
- R8 **Descriptions stay English** (`lang="en"`), with a note that they are what assistants read; titles, field names and types too. Area labels and role names are localized.
- R9 **Unavailable tools are dimmed and badged** ("needs Operator"), grouped by area in registry order; no filter (about 60 tools on one page reads fine).
- R10 **Token links:** "Settings → API tokens" links for an admin or owner (organization tokens need tokens.manage); others read that an admin creates it. "Account → API tokens" links for everyone (personal tokens).
- R11 (fix round 1, review M2) **No cache for the catalogue.** It costs about 10 ms and one in-memory session per page view, from a static registry. — Not warranted now. — If the registry grows or the page starts polling: keep the role-independent `[]CatalogueTool` on a service struct (built once) and compute `Available` per call.
- R12 (fix round 1, review M4) **Unavailable tools are marked by their pill only**; the name takes the muted text colour and nothing is faded, so no text drops below AA contrast.

## Review Focus
- A registry tool missing from the catalogue, or out of order: `TestCatalogueListsEveryRegistryTool`.
- Wrong hints or area facts (a destructive tool shown as read): `TestCatalogueFacts` (reject_device destructive and personal-only, list_hosts read, add_monitoring_group_host's area and minimum role).
- Inputs not matching the wire schema, including `defineExact` tools: `TestCatalogueInputs` (field order, required, type, description for `add_monitoring_group_host` and `request_run`).
- A viewer sees write tools marked unavailable, an extra makes `approve_device` available: `TestAssistantToolCatalogue` (api).
- Every member can read it, an outsider cannot: `TestAssistantToolCatalogueAccess` (api).
- Explorer headers unchanged: existing `security_headers_internal_test.go` stays green.
- SPA marks rather than hides, links follow the role: `DeveloperPage.test.tsx`.
- Fix round 1: availability equals the endpoint's own decision for a personal and an organization token (`TestCatalogueAgreesWithAllowedFor`); an API token reads the catalogue, an assistant token is refused outside and through the endpoint (`TestAssistantToolCatalogueTokens`); the personal token link goes to `/account/tokens` (`DeveloperPage.test.tsx`).

## Tasks
1. **tenancy:** `MinimumRole(a Area) (Role, bool)`. Test `TestMinimumRole` in `areas_test.go`.
2. **mcp:** `catalogue.go` (`Catalogue(ctx, role, extras) ([]CatalogueTool, error)`, `CatalogueTool`, `CatalogueInput`). Tests in `catalogue_test.go`: `TestCatalogueListsEveryRegistryTool`, `TestCatalogueFacts`, `TestCatalogueInputs`, `TestCatalogueAvailability`.
3. **api:** `assistant_tools_handlers.go`, registered beside the assistant settings. Tests `TestAssistantToolCatalogue`, `TestAssistantToolCatalogueAccess` in `assistant_tools_handlers_test.go`. Regenerate the SPA client.
4. **SPA:** `useAssistantTools.ts`; `features/developer/{developerTabs.ts,catalogue.ts,DeveloperPage.tsx,ApiTab.tsx,McpTab.tsx}`; `tokens.manage` in `lib/roles.ts`; route; sidebar entry; i18n `developer` EN/DE. Tests `developerTabs.test.ts`, `catalogue.test.ts`, `DeveloperPage.test.tsx`, the shell's Developer entry test.
5. **docs:** backlog row done.
