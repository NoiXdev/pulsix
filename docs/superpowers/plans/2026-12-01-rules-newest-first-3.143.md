# Rules list newest first (backlog 3.143) Implementation Plan

**Goal:** The rules list's unsorted order is newest first. **Architecture:** SPA only: `web/src/features/checks/ruleOrder.ts` `newestFirst` replaces `orderByMetric`. **Spec:** docs/BACKLOG.md row 3.143.

## Global Constraints
- The evaluator's load order (`ListRules`, `internal/rules/load_sql.go`) and the API stay untouched.
- A column sort the user picks still wins (it replaces the unsorted order in `useListView`).

## Rulings
- R1 Sort in the browser, not in the API or SQL — the page already loads one request and sorts client side; `ListRules` also feeds the evaluator — cost if wrong: a later server-paged list needs its own ORDER BY.
- R2 Tie-break id descending (exact reverse of the server's created_at, id order) — deterministic — cost: none.
- R3 Drop the group-by-metric default order — it cannot coexist with newest first; the Metric column stays and is sortable — cost: an override rule no longer sits next to its base rule until the user sorts by Metric.
- R4 `orderByMetric` is removed, not kept — no other caller — cost: none.
- R5 e2e specs keep their name search (still valid); only a stale comment is updated — cost: none.

## Review Focus
- Equal created_at falls back to id descending: `RulesPage.list.test.tsx` "lists the newest rule first".
- Explicit sort overrides default: existing "Rule" sort test in the same file.

## Task 1
Files: `ruleOrder.ts`, `RulesPage.tsx`, `ruleColumns.tsx` (comment), `RulesPage.list.test.tsx`, `RulesPage.test.tsx`, `e2e/rules.spec.ts` (comment). Interface: `newestFirst(rules: readonly Rule[]): Rule[]`.
