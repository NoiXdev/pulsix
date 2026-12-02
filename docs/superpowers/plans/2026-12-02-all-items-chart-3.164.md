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
- R1 The aggregate default lives in the descriptors, the one source: `MetricSpec.Aggregate` (json `aggregate`) is sum, avg, min, max or `none` on every numeric metric. A plugin sets it explicitly where the name misleads; `DefaultAggregate(name)` fills only an empty one in `plugin.descriptor()`. The SPA reads it from GET /check-plugins and the API's default comes from `checkplugins.AggregateOf` (fix round 1, review I3) — cost if wrong: none; one field per metric.
- R2 Name fallback by suffix: `_bytes_per_s`, `_per_s`, `_bytes`, `_bps` → sum; `_pct`, `_percent` → avg; `celsius` → max; anything else → none (no All-items chart). Explicit overrides (fix round 1, I3/M4): max for capacity percentages (`disk.used_pct`, `disk.inodes_used_pct`, `zfs.capacity_pct`, `zfs.fragmentation_pct`, `pve.used_pct`, `pve.memory_pct`, `smart.nvme_percentage_used`, `docker.memory_percent`), for error counters (`zfs.errors_*`, `zfs.data_errors`, `smart.reallocated_sectors`, `smart.pending_sectors`, `smart.offline_uncorrectable`, `smart.nvme_media_errors`) and for the worst replica (`pg.replica_lag_bytes`, `pg.replica_lag_seconds`); min for `smart.nvme_available_spare_pct`; sum for the rate `snmp.if.errors`; none for thresholds and fixed values (`temp.high_celsius`, `temp.critical_celsius`, `zfs.size_bytes`, `pve.total_bytes`, `redis.memory_max_bytes`) and counts (`docker.restart_count`, `docker.exit_code`, `smart.power_on_hours`, `raid.devices_*`). Load percentages (`docker.cpu_percent`, `pve.cpu_pct`) stay avg. `_bps` is added beyond the dispatch's list (snmp interface rates are the switch's "network cards") — cost: none, the select still offers all four.
- R3 Counts, fixed values and discrete metrics carry `none` (R2): the SPA offers no entry, and GET .../metrics/items refuses such a metric with 400 in both modes, whatever `agg` says (fix round 2, re-review N2). A metric no descriptor declares (a local check's own) is served, but aggregate mode then needs an explicit `agg` — cost if wrong: a future metric whose name suggests a fold it should not have needs `Aggregate: AggNone` on its spec.
- R4 The SPA offers the entry only for a metric with a hint and ≥ 2 distinct named items with a non-label reading on that check — whole-host metrics (item "") never qualify — cost: none.
- R5 Item "" is excluded from both queries (`item <> ''`): a hardware plugin's whole-host row next to its items would double-count in a sum — cost if wrong: none known; no plugin reports a metric only for "" and wants it in an all-items view.
- R6 Aggregate = per-item average within the bucket first, then sum/avg/min/max across the items present in that bucket, so one item's sample rate cannot skew the result — pinned by `TestItemsAggregateAveragesEachItemFirst` — cost if wrong: avg across raw samples would weight chatty items.
- R7 Overlay picks the top N in SQL by peak = the highest **bucket average** in the window (what the chart shows, not a raw spike), ties by item name; `limit` defaults to 10, accepted 1–50; the answer carries `total_items` (items with data in the window) — cost if wrong: a one-sample spike invisible in the chart cannot promote an item.
- R8 Vantages: the endpoint reads only the check's combined series (check_samples); there is no `vantage` parameter — cost: per-vantage all-items views are a later item.
- R9 Discrete refusal mirrors the single endpoint: any current row of (check, metric) with a label → 400; no current row with a named item → 404 — cost: none.
- R10 Overlay colours: five hues validated on the dark surface (#00A8C6, #e76624, #9887ef, #e24d8b, #338ced; dark: all checks pass, light: contrast warn relieved by the text legend), and the same five dashed: ten styles. Tokens `--px-chart-1..5` in globals.css (tokens.css is the brand's verbatim copy) — cost: two dashed lines share a hue with two solid ones; the legend names every line.
- R11 Colour follows the entity: a line's style is an FNV-1a hash of the item name mod 10 (fix round 1, M1), so an item keeps its colour when the top N changes and in every chart; two names may share a style, the legend text tells them apart. The legend is ordered by name — cost: occasional style collisions among ten lines.
- R16 No cheaper pre-pass for the overlay's top N (fix round 1, I1): ranking by peak (the highest bucket average) needs every sample of every item in the window, so a pre-pass reads the same rows, and reading the N series afterwards only adds a second read; ranking by something cheaper (the current value from check_current) would change what "top" means. Mitigations instead: the panel refreshes by range (30 s at 1 h, 60 s at 24 h, 2 min at 7 d, 5 min at 30/90 d, `itemsRefetchMs`), and `TestItemsSeriesNinetyDays` EXPLAINs both generated statements and requires `check_samples_lookup_idx` (skip scan over `item`) with no sequential scan — cost if wrong: a host with hundreds of items at 90 d still costs a few seconds per refresh, every 5 min.
- R18 Error counters default to max, not none (fix round 2, re-review N1, owner's ruling): `zfs.errors_read`, `zfs.errors_write`, `zfs.errors_checksum`, `zfs.data_errors`, `smart.reallocated_sectors`, `smart.pending_sectors`, `smart.offline_uncorrectable` and `smart.nvme_media_errors` are counts, but per device or pool the worst one is what an operator watches, so they keep an all-items chart that shows the worst device; R3's none stays for counts with no such reading (restart counts, exit codes, power-on hours, device tallies) — cost: none.
- R17 A value with no neighbour is drawn as a point even past the 40-point marker threshold (`isolatedIndices`, fix round 1, M2) — cost: none.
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
- Defaults: `TestDefaultAggregate`, `TestNumericMetricsCarryAnAggregate`, `TestAggregateOverrides` (checkplugins) and the API's descriptor-default subtest (replica lag → max).
- 90-day plan: `TestItemsSeriesNinetyDays` (checks).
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
