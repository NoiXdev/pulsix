# Catch up to the SPA coverage targets (backlog 7.127, SPA part) — implementation plan

**Goal:** raise the SPA's global statement coverage from 93.9 % (20 958 of 22 316) to at least 95.0 %, move as many of the 54 files on `scripts/coverage/spa-legacy.tsv` as possible to 80 % or more and off the list, and raise `scripts/coverage/spa-baseline.txt` to the new measured value.

**Architecture:** tests only. Each area's missing statements are reached through the page a user sees: rendered with the existing helpers (`renderRoutes`, `renderListPage`, `mockApi`, `pickOption`, `acceptConfirm`, `wholeList`), driven with Testing Library, asserting visible text and the requests sent. No production code changes.

**Spec:** `docs/BACKLOG.md` row 7.127; the gate is `scripts/coverage-spa.sh` (backlog 7.126, plan `2026-12-02-coverage-ratchet-7.126.md`).

## Global Constraints
- No production code changes. A real bug gets a failing test marked `it.fails` with a comment, and is listed in the report.
- Behaviour tests only: no tests that only execute lines, no snapshots.
- `npm run lint` and `npx tsc -b` stay clean; the whole vitest suite stays green.
- Measure with `npx vitest run --coverage`, then `COVERAGE_GATE_RATCHET=enforce bash scripts/coverage-spa.sh`.

## Rulings
- R1 The 24 `*Columns.tsx` files on the list miss only their `sortValue` callbacks; they are covered by one table-driven test per list page that opens the page sorted by each column (`?sort=<key>&order=asc`, the same URL a header click writes) and asserts the row order — that is the behaviour the callback exists for — cost if wrong: none; a header click and the URL take the same path through `clientRows`.
- R2 New test files sit next to the page they drive (`<Page>.edit.test.tsx` for write paths), extending an existing test file where one already covers that page's area — cost if wrong: none.
- R3 Error paths use a real non-2xx `Response` with a `detail` body from the mock route, so the message shown is the one `unwrap` derives — cost if wrong: none.
- R4 i18n files on the list (`src/i18n/en/*.ts`) are covered by rendering the component that uses the string; a string no component uses is reported, not tested on its own — cost if wrong: an unused string keeps its file under 80 % until it is deleted.
- R5 The baseline is raised to the measured value truncated to 0.1, as covgate prints it; each file at 80 % or more leaves the list in the same commit as its tests — cost if wrong: CI fails "remove it" until the entry goes.
- R6 One commit per SPA area (`test(web): …`); the list and baseline edits ride with the last commit of the area that moved them, the baseline with the final one — cost if wrong: none.

## Review Focus
- Sorting by every column orders rows by that column's value, nulls last: each `*.list.test.tsx` "sorts by every column".
- Write failures stay visible and keep the user's input (dialogs stay open with the server's `detail`): the `.edit.test.tsx` files.
- Confirmed deletes navigate away only on success: `StatusPageEditor.edit.test.tsx`, `Incidents.test.tsx` ("stays on … when the delete fails").

## Tasks
1. Status pages: `StatusPageEditor.edit.test.tsx` (component dialog edit paths, sections, page settings, delete); `Incidents.test.tsx` (update edit, post/delete failures, incident edit and delete).
2. Notifications: `RotationsPage.edit.test.tsx` (rotation dialog create/edit, stand-ins), `StepsEditor.test.tsx`, `DeliveryWindowFields.test.tsx`, `AlertRoutesPage.list.test.tsx` (scope names).
3. List columns: "sorts by every column" in each list page's `*.list.test.tsx`.
4. Remaining hooks and components on the list (lock, push, triggers, hosts, inventory, playbooks, repos, templates, shell, code editor, passkeys).
5. Re-measure, prune `spa-legacy.tsv`, raise `spa-baseline.txt`, append the SPA note to backlog 7.127.
