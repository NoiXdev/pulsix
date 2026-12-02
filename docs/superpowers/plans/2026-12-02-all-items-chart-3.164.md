# All-items chart (backlog 3.164) Implementation Plan

**Goal:** One chart for all items of a metric on a host's check: an **overlay** (each item its own line, top 10 by peak) or an **aggregate** (one line, sum/avg/min/max across items per bucket).
**Architecture:** `GET /api/v1/orgs/{org}/hosts/{id}/metrics/items` (internal/api/host_metric_items_handlers.go) → `checks.Service.ItemsOverlayForHost` / `ItemsAggregateForHost` (internal/checks/item_series.go) → two sqlc queries over check_samples on the single series' time_bucket grid. The aggregate default is a descriptor hint (`checkplugins.MetricSpec.Aggregate`, from `checkplugins.DefaultAggregate`). SPA: `HostCheckAllItems` rows under a check's values open `MetricItemsPanel`, which draws the overlay with the new presentational `web/src/ui/MultiSeriesChart.tsx` and the aggregate with the existing `MetricChart`.
**Spec:** docs/BACKLOG.md row 3.164 plus the dispatch's decisions 1–7.

## Global Constraints
- Same permission (`checks.read`), same ranges and bucket counts (`metricRanges`) and the same NaN/Inf/±1e100 filters as `GET .../metrics`.
- Layering: handler → service → store (sqlc); no SQL or HTTP in the service.
- `src/ui` imports nothing but types from `src/api`; MetricChart's single-series use is untouched.
- Read-only feature: no migration, no protocol change, no new table.

## Rulings
- R1 The aggregate default lives in the descriptors: `MetricSpec.Aggregate` (json `aggregate`), filled for every numeric metric by `DefaultAggregate(name)` in `plugin.descriptor()`; the SPA reads it from GET /check-plugins — one mapping, in Go, table-tested; no SPA copy to drift — cost if wrong: a metric needing another default needs an explicit field on its spec (the fill only sets an empty one).
- R2 Mapping by name suffix: `_bytes_per_s`, `_per_s`, `_bytes`, `_bps` → sum; `_pct`, `_percent` → avg; `celsius` → max; anything else → none (no All-items chart). `_bps` is added beyond the dispatch's list (snmp interface rates are the switch's "network cards") — cost: none, the select still offers all four.
- R3 "Counts never get one" is enforced by R2: counts (`restart_count`, `errors_read`, `nodes`, …) match no suffix, so they carry no hint and the SPA offers no entry; the server itself serves any numeric metric (a read, nothing to protect) — cost if wrong: a future count named `*_bytes` would get an entry; give its spec an explicit opt-out then.
- R4 The SPA offers the entry only for a metric with a hint and ≥ 2 distinct named items with a non-label reading on that check — whole-host metrics (item "") never qualify — cost: none.
- R5 Item "" is excluded from both queries (`item <> ''`): a hardware plugin's whole-host row next to its items would double-count in a sum — cost if wrong: none known; no plugin reports a metric only for "" and wants it in an all-items view.
- R6 Aggregate = per-item average within the bucket first, then sum/avg/min/max across the items present in that bucket, so one item's sample rate cannot skew the result — pinned by `TestItemsAggregateAveragesEachItemFirst` — cost if wrong: avg across raw samples would weight chatty items.
- R7 Overlay picks the top N in SQL by peak = the highest **bucket average** in the window (what the chart shows, not a raw spike), ties by item name; `limit` defaults to 10, accepted 1–50; the answer carries `total_items` (items with data in the window) — cost if wrong: a one-sample spike invisible in the chart cannot promote an item.
- R8 Vantages: the endpoint reads only the check's combined series (check_samples); there is no `vantage` parameter — cost: per-vantage all-items views are a later item.
- R9 Discrete refusal mirrors the single endpoint: any current row of (check, metric) with a label → 400; no current row with a named item → 404 — cost: none.
- R10 Overlay colours: five hues validated on the dark surface (#00A8C6, #e76624, #9887ef, #e24d8b, #338ced; dark: all checks pass, light: contrast warn relieved by the text legend), slots 6–10 repeat them dashed. Tokens `--px-chart-1..5` in globals.css (tokens.css is the brand's verbatim copy) — cost: two dashed lines share a hue with two solid ones; the legend names every line.
- R11 Colour follows the entity: the panel orders the returned series by item name before colouring, so a refresh that reorders peaks does not repaint — cost: the legend is alphabetical, not by peak.
- R12 Legend toggles are HTML buttons (`aria-pressed`, item name as text) under the canvas, uPlot's own legend stays off; hidden items are kept by name across data refreshes — cost: none.
- R13 Aggregate mode reuses `MetricChart` (one series); overlay gets `MultiSeriesChart`. Both load lazily through metricChartImport.ts — cost: none.
- R14 One graph open at a time across the table, as today: opening an all-items panel closes the single graph and vice versa (state in HostChecksTable) — cost: none.
- R15 Per-core CPU is out of scope; a backlog `idea` row is added — cost: none.

## Review Focus
- Sample-rate skew in aggregate: `TestItemsAggregateAveragesEachItemFirst` (checks, integration).
- Top N + total and tie order: `TestItemsOverlayTopNByPeak` (checks).
- Item "" excluded: `TestItemsOverlayIgnoresWholeHostItem` (checks).
- Tenant isolation: `TestHostMetricItems/another organization's host` (api, 404) and `TestItemsSeriesOrgIsolation` (checks).
- Non-finite stored values: `TestHostMetricItemsSkipNonFinite` (api).
- Defaults: `TestDefaultAggregate` (checkplugins, table) and the API's agg default subtest.
- SPA: alignment with gaps `multiSeries.test.ts`; legend toggle `MultiSeriesChart.test.tsx`; entry gating `allItems.test.ts`; panel modes + "and K more" `MetricItemsPanel.test.tsx`.

## Task 1 — descriptor hint
Files: `internal/checkplugins/aggregate.go` (+ `_test.go`), `descriptor.go` (field), `registry.go` (fill), SPA fixture regenerated. Interface: `type Aggregate string` (`AggSum`, `AggAvg`, `AggMin`, `AggMax`), `func DefaultAggregate(metric string) Aggregate`, `func ParseAggregate(s string) (Aggregate, bool)`. Tests: `TestDefaultAggregate`, `TestNumericMetricsCarryTheirDefault`.

## Task 2 — store and service
Files: `internal/db/queries/checks.sql` (`ItemsOverlayForHost`, `ItemsAggregateForHost`), `internal/checks/item_series.go`, `item_series_sql.go`, `item_series_test.go`, fake in `samples_test.go`. Interface: `ItemsOverlayForHost(ctx, org, host, ItemsQuery) (ItemsOverlay, error)`, `ItemsAggregateForHost(ctx, org, host, ItemsQuery) (ItemsAggregate, error)`; `ItemsQuery{CheckKey, Metric, From, To, Buckets, Limit, Agg}`. Tests: the Review Focus ones plus `TestItemsQueryRejectsBadInput` (fake store).

## Task 3 — API
Files: `internal/api/host_metric_items_handlers.go` (+ `_test.go`), registered from `registerHostCheckRoutes`; client regenerated. Query: `check`, `metric`, `range`, `mode=overlay|aggregate` (default overlay), `agg` (default the hint, else 400), `limit`. Body: `check, metric, range, mode, agg?, from, to, total_items, series[{item, peak, points}], points`. Tests: `TestHostMetricItems` subtests (overlay, aggregate default/explicit, validation 400s, discrete 400, unknown 404, stranger 403, foreign host 404), `TestHostMetricItemsSkipNonFinite`.

## Task 4 — SPA
Files: `web/src/ui/multiSeries.ts` (+test: `alignSeries`, `seriesStyle`), `web/src/ui/MultiSeriesChart.tsx` (+test), `web/src/api/hooks/useMetricItems.ts`, `web/src/features/hosts/allItems.ts` (+test: `allItemsMetrics`), `graphRanges.ts` (shared range offer), `MetricItemsPanel.tsx` (+test), `HostCheckAllItems.tsx`, `HostCheckDetail.tsx`, `HostChecksTable.tsx`, `hostChecks.ts` (`MetricKinds.aggregates`), i18n en/de, globals.css tokens.

## Task 5 — docs
BACKLOG 3.164 done (`User docs: pending`), new idea row for per-core cpu items.
