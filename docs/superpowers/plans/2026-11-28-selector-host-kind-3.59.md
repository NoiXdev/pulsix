# Select hosts by kind in a selector (backlog 3.59) — implementation plan

**Goal:** close backlog row 3.59 (`grep -nE "^\| 3\.59 " docs/BACKLOG.md`): a monitoring-group selector can name the host kind (3.57), spelled `host.kind`, for example `host.kind = client` or `role = db and host.kind = server`, with `=`, `!=` and `in (…)`.

**Architecture:** one grammar (`internal/hosts/selector`) with two evaluators, `Matches` (Go) and `SQL` (a fragment over the hosts alias `h`). Every selector reaches the hosts it matches through one of them: `hosts.SQLStore.QueryHosts` (monitoring-group preview, the resolver's `loadResolveBundle`/`groupHosts` and so the 3.19 cache, `GroupsForHost`, `POST /hosts/query`, the fleet roster) and `rules.SQLStore.HostStates` (fleet roll-ups by group). Both alias `hosts` as `h`, so a `host.kind` condition compiles to `h.kind …` and needs no change in either caller. The SPA has no selector parser; its live preview asks the server. The parser gains a field condition for `host.kind`; a strict mode (`Parse`) for every selector a person writes now, and a lenient one (`ParseStored`) for evaluating stored selectors, so nothing stored before this release stops parsing.

**Spec:** the backlog row; owner's ruling in the dispatch (the `host.kind` spelling; `kind=…` keeps meaning the tag). Context: 3.57 (kind), 3.19 (resolve generation, migration 00143), 7.41 (selector bounds).

## Global Constraints
- Layers per `CLAUDE.md`. `selector` cannot import `hosts` (hosts imports selector): it keeps its own list of kinds, pinned against `hosts.KindServer`/`KindClient` by a test in `hosts`.
- Tests: `go test -race -timeout 900s ./internal/{hosts,checks,rules,app}/...`, `internal/api` with `-timeout 1800s -run`; never `go test ./...`, `make test` or `internal/e2e`. `golangci-lint run`, `gofmt -s -l` clean. SPA: vitest on touched files, `npm run lint`, `npx tsc --noEmit`.
- Migration 00145 additive (a new trigger only). No proto or OpenAPI change.

## Rulings
- **R1 `host.` is a reserved key prefix; `host.kind` is its only field.** Any other `host.<x>` is refused when a selector is written ("only host.kind is supported"). — Why: YAGNI; name, zone, monitored have other filters already, and reserving the prefix now keeps adding fields later non-breaking. — Cost if wrong: a field someone wants needs one more case in the parser.
- **R2 Operators: `=`, `!=`, `in (…)`; `host.kind exists` is refused** when written (always true, so it can only be a mistake). Values must be `server` or `client`, refused otherwise with the allowed values named. — Cost if wrong: none; a value added to the column needs it added to `selector`'s list (the pin test fails first).
- **R3 Strict on write, lenient on read.** `Parse` (group create/update, preview, `POST /hosts/query`, the fleet tag filter) applies R1/R2. `ParseStored` (the resolver's matcher, the fleet's group filter, `rules.HostStates`) accepts what the grammar accepted before: `host.<other>` stays a tag key there, and `host.kind` with any value is the field (an unknown value matches no host, `!=` every host, `exists` every host). — Why: a stored selector that stops parsing fails the whole organization's resolve (`loadResolveBundle` returns the error), which would stop every check of the organization. — Cost if wrong: two entry points to keep straight; a caller using the wrong one either refuses a stored selector (loud) or lets a written one past R1/R2 (still evaluated consistently).
- **R4 A tag key starting with `host.` can exist today** (manual tags accept `[a-z0-9_.-]{1,64}`; fact tags are only `os`, `arch`, `virt`). From now on a manual tag key under `host.` is refused (service and the SPA chip editor), and the fleet's `?tag=` filter refuses it, so `?tag=host.kind=client` cannot mean the field in the roster and the tag in the roll-ups. A stored selector naming a tag `host.kind` now reads the field; one naming another `host.<x>` tag keeps reading the tag (R3) until it is next saved, when it is refused. — Why: the owner's spelling puts the field in the tag-key namespace; reserving the prefix is the only way the two cannot be confused going forward. — Cost if wrong: a host that still carries a legacy `host.<x>` manual tag cannot have its tags saved until that tag is renamed (the error names it). Noted in `docs/upgrades.md`.
- **R5 Resolve-generation: migration 00145 adds a trigger** `hosts_resolve_generation_kind_upd` (`AFTER UPDATE … WHEN (OLD.kind IS DISTINCT FROM NEW.kind)`) on the existing function, beside 00143's `hosts_resolve_generation_upd`, instead of replacing that trigger. — Why: additive; the once-per-transaction mark makes a write changing both kind and monitored still update the organization once. — Cost if wrong: none.
- **R6 `Matches` takes the host's kind:** `Matches(kind string, tags map[string]string)`. Only tests and fakes call it; a signature without the kind would silently read `""` for every host. 
- **R7 Skew:** an older manager parses `host.kind = client` as a tag and resolves the group to no host until it is replaced; create such selectors after every manager runs this release. Noted in `docs/upgrades.md`.

## Review Focus
- SQL and Go agree on `host.kind` with every operator, mixed with tags (`TestSQLStoreQueryHostsAgreesWithMatches` with kinds).
- `kind = client` is still the tag (`TestSelectorHostKindIsNotTheKindTag`).
- Strict refusals with clear messages: `host.name`, `host.kind = desktop`, `host.kind exists`; lenient parse of each (`TestParseRefusesHostFields`, `TestParseStoredKeepsLegacySelectors`).
- Kinds pinned to `hosts.Kind` (`TestSelectorKindsMatchHostKinds`).
- Changing a host's kind moves the resolve generation (`TestResolveGenerationMovesOnEveryInputWrite` case "host kind changed").
- A monitoring group `host.kind = client` resolves to the client host through the real wiring (`TestMonitoringGroupSelectsByHostKind`, API).
- A manual tag `host.x` is refused; `?tag=host.kind=client` is refused (`TestValidateTagsReservesHostPrefix`, fleet API test).

## Task 1: Grammar
**Files:** `internal/hosts/selector/{selector,parser}.go`, `selector_test.go`, `internal/hosts/tags_test.go` (fake), `tags_store_sql_test.go`, `kind_test.go`.
- Failing tests, then the field condition, `Parse`/`ParseStored`, `Matches(kind, tags)`, `SQL`. Commit `feat(selector): select hosts by host.kind`.

## Task 2: Callers and the tag prefix
**Files:** `internal/app/checks_ports.go`, `internal/rules/states_store.go`, `internal/api/fleet_handlers.go`, `internal/hosts/tags.go`, tests.
- Failing tests, then `ParseStored` at the three stored-selector sites, the reserved prefix for tags and the fleet filter. Commit `feat(hosts): reserve the host. tag prefix for selector fields`.

## Task 3: Resolve generation
**Files:** `internal/db/migrations/00145_hosts_kind_resolve_generation.sql`, `internal/checks/resolve_generation_store_test.go`.
- Failing case, then the trigger. Commit `fix(checks): move the resolve generation when a host's kind changes`.

## Task 4: GUI
**Files:** `web/src/features/checks/MonitoringGroupsPage.tsx`, `web/src/features/hosts/selectorInput.ts`, `web/src/i18n/{en,de}/{checks,hosts}.ts`, tests.
- Failing tests, then the selector hint under the field and the chip editor's reserved-prefix error. Commit `feat(web): explain host.kind in the monitoring-group editor`.

## Task 5: Docs
- Backlog 3.59 → done; `docs/upgrades.md`. Commit `docs: backlog 3.59 done`.
