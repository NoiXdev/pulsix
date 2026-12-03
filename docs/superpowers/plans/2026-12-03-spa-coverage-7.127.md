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
- R1 The 24 `*Columns.tsx` files on the list miss only their `sortValue` callbacks; they are covered by one table-driven test per list page that presses each sortable column's header and asserts the row order — that is the behaviour the callback exists for. Fixtures put a missing value in each column where one is possible, so nulls-last is pinned too — cost if wrong: none.
- R2 New test files sit next to the page they drive (`<Page>.edit.test.tsx` for write paths), extending an existing test file where one already covers that page's area — cost if wrong: none.
- R3 Error paths use a real non-2xx `Response` with a `detail` body from the mock route, so the message shown is the one `unwrap` derives — cost if wrong: none.
- R4 i18n files on the list (`src/i18n/en/*.ts`) are covered by rendering the component that uses the string; a string no component uses is reported, not tested on its own — cost if wrong: an unused string keeps its file under 80 % until it is deleted.
- R5 The list is pruned and the baseline raised once, after the last test commit, from one full measurement; the baseline goes to 95.0, not the measured 95.6, because covgate caps it at the target and refuses a baseline above 95 (7.126 R7) — cost if wrong: the intermediate commits would fail the gate's "remove it" rule on their own; only the branch head is gated.
- R6 One commit per SPA area (`test(web): …`), the list and baseline with the backlog note — cost if wrong: none.
- R7 `src/features/users/userColumns.tsx` stays on the list: its three uncovered statements are `sortValue` callbacks of a list sorted on the server (`useListView` mode `server`), which no page calls; covering them needs a production change (drop the callbacks) — cost if wrong: one file stays listed at 70.0 %.
- R8 `src/i18n/en/common.ts` stays on the list: its one uncovered statement is the `rowActions` string no component uses (the row menu's label comes from elsewhere); only deleting it moves the file — cost if wrong: one file stays listed at 50.0 %.
- R9 `useHostActions`'s `open` is never called by any component either (the row menu uses `useHostListActions`); the file still reaches 92.9 % without it — cost if wrong: none.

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
