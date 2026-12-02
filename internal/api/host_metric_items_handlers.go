package api

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/noixdev/pulsix/internal/checkplugins"
	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// defaultOverlayItems is how many items an overlay draws unless asked.
const defaultOverlayItems = 10

type hostMetricItemsInput struct {
	Org    string `path:"org"`
	ID     string `path:"id"`
	Check  string `query:"check" doc:"The check key, as reported by GET /hosts/{id}/checks"`
	Metric string `query:"metric" doc:"A numeric metric the check reports for several items"`
	Range  string `query:"range" doc:"One of 1h, 24h, 7d, 30d, 90d"`
	Mode   string `query:"mode" doc:"overlay (default): one series per item, the items with the highest peak first; aggregate: one series folded across the items"`
	Agg    string `query:"agg" doc:"aggregate only: sum, avg, min or max across the items present in each bucket, each item averaged within the bucket first; defaults to the metric's aggregate in GET /check-plugins, and is required for a metric the descriptors do not declare; a metric whose aggregate is none has no all-items chart (400)"`
	Limit  int    `query:"limit" doc:"overlay only: how many items to return, 1 to 50; 0 or absent means 10"`
}

type metricItemSeriesDTO struct {
	Item   string           `json:"item"`
	Peak   float64          `json:"peak" doc:"The item's highest bucket value in the window"`
	Points []metricPointDTO `json:"points" nullable:"false"`
}

type hostMetricItemsOutput struct {
	Body struct {
		Check      string                `json:"check"`
		Metric     string                `json:"metric"`
		Range      string                `json:"range"`
		Mode       string                `json:"mode" enum:"overlay,aggregate"`
		Agg        string                `json:"agg,omitempty" enum:"sum,avg,min,max" doc:"The fold applied; aggregate only"`
		From       time.Time             `json:"from"`
		To         time.Time             `json:"to"`
		TotalItems int                   `json:"total_items" doc:"How many items had samples in the window; an overlay returns at most limit of them"`
		Series     []metricItemSeriesDTO `json:"series" nullable:"false" doc:"overlay: one series per item, highest peak first (ties by name); empty for aggregate"`
		Points     []metricPointDTO      `json:"points" nullable:"false" doc:"aggregate: the folded series; empty for overlay"`
	}
}

// registerHostMetricItemsRoute wires backlog 3.164's all-items chart: one
// metric across every named item of a host's check. Same permission,
// ranges and buckets as GET /hosts/{id}/metrics; a check probed from
// several vantage points answers with its combined series only.
func registerHostMetricItemsRoute(hapi huma.API, deps Deps) {
	huma.Get(hapi, "/api/v1/orgs/{org}/hosts/{id}/metrics/items", func(ctx context.Context, in *hostMetricItemsInput) (*hostMetricItemsOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermChecksRead)
		if err != nil {
			return nil, err
		}
		hostID, err := parseUUID(in.ID, "host id")
		if err != nil {
			return nil, err
		}
		q, spec, err := parseMetricItems(in)
		if err != nil {
			return nil, err
		}
		if _, err := deps.Hosts.GetHost(ctx, scope.OrgID, hostID); err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		current, err := deps.Checks.CurrentForHost(ctx, scope.OrgID, hostID)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		if err := requireNumericItems(current, q.CheckKey, q.Metric); err != nil {
			return nil, err
		}

		q.To = time.Now()
		q.From = q.To.Add(-spec.window)
		out := &hostMetricItemsOutput{}
		out.Body.Check, out.Body.Metric, out.Body.Range = q.CheckKey, q.Metric, in.Range
		out.Body.From, out.Body.To = q.From, q.To
		out.Body.Series, out.Body.Points = []metricItemSeriesDTO{}, []metricPointDTO{}
		if q.Agg != "" {
			agg, err := deps.Checks.ItemsAggregateForHost(ctx, scope.OrgID, hostID, q)
			if err != nil {
				return nil, mapChecksErr(ctx, err)
			}
			out.Body.Mode, out.Body.Agg, out.Body.TotalItems = "aggregate", string(q.Agg), agg.TotalItems
			out.Body.Points = finitePoints(agg.Points)
			return out, nil
		}
		overlay, err := deps.Checks.ItemsOverlayForHost(ctx, scope.OrgID, hostID, q)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		out.Body.Mode, out.Body.TotalItems = "overlay", overlay.TotalItems
		for _, s := range overlay.Series {
			out.Body.Series = append(out.Body.Series, metricItemSeriesDTO{Item: s.Item, Peak: s.Peak, Points: finitePoints(s.Points)})
		}
		return out, nil
	})
}

// parseMetricItems checks the request's own parameters and turns them into
// a query without its window: Agg is set exactly when the mode is
// aggregate, Limit exactly when it is overlay.
func parseMetricItems(in *hostMetricItemsInput) (checks.ItemsQuery, metricRangeSpec, error) {
	q := checks.ItemsQuery{CheckKey: strings.TrimSpace(in.Check), Metric: strings.TrimSpace(in.Metric)}
	spec, ok := metricRanges[in.Range]
	if q.CheckKey == "" || q.Metric == "" {
		return q, spec, huma.Error400BadRequest("check and metric are required")
	}
	if !ok {
		return q, spec, huma.Error400BadRequest("range must be one of " + strings.Join(metricRangeNames, ", "))
	}
	q.Buckets = spec.buckets
	// The descriptors are the one source of the fold (a plugin overrides
	// what the name suggests). A metric they mark none — a count, a
	// threshold, a fixed size — has no all-items chart in either mode; one
	// they do not declare is left to the checks below.
	fold, declared := checkplugins.AggregateOf(q.Metric)
	if declared && fold == checkplugins.AggNone {
		return q, spec, huma.Error400BadRequest(fmt.Sprintf("metric %q has no all-items chart", q.Metric))
	}
	switch in.Mode {
	case "", "overlay":
		q.Limit = in.Limit
		if q.Limit == 0 {
			q.Limit = defaultOverlayItems
		}
		if q.Limit < 1 || q.Limit > checks.MaxOverlayItems {
			return q, spec, huma.Error400BadRequest(fmt.Sprintf("limit must be between 1 and %d", checks.MaxOverlayItems))
		}
	case "aggregate":
		if in.Agg == "" {
			// An undeclared metric has no default; the caller names one.
			if q.Agg = fold; q.Agg == checkplugins.AggNone {
				return q, spec, huma.Error400BadRequest(fmt.Sprintf("metric %q has no default aggregate; name one in agg (sum, avg, min or max)", q.Metric))
			}
		} else if q.Agg, ok = checkplugins.ParseAggregate(in.Agg); !ok {
			return q, spec, huma.Error400BadRequest("agg must be one of sum, avg, min, max")
		}
	default:
		return q, spec, huma.Error400BadRequest("mode must be overlay or aggregate")
	}
	return q, spec, nil
}

// requireNumericItems is requireNumericMetric across a check's named
// items: a label on any of them makes the metric discrete (400), and no
// named item reporting it at all is a 404.
func requireNumericItems(current []checks.Current, checkKey, metric string) error {
	found := false
	for _, c := range current {
		if c.CheckKey != checkKey || c.Metric != metric || c.Item == "" {
			continue
		}
		if c.Label != nil {
			return huma.Error400BadRequest(fmt.Sprintf(
				"metric %q of check %q is a discrete value (%q), not a number; only numeric metrics have a graph",
				metric, checkKey, *c.Label))
		}
		found = true
	}
	if !found {
		return huma.Error404NotFound(fmt.Sprintf("host has no item reporting metric %q for check %q", metric, checkKey))
	}
	return nil
}

// finitePoints leaves out what JSON cannot carry (backlog 3.11c).
func finitePoints(points []checks.Point) []metricPointDTO {
	out := make([]metricPointDTO, 0, len(points))
	for _, p := range points {
		if checks.ValueProblem(p.Value) != "" {
			continue
		}
		out = append(out, metricPointDTO{At: p.At, Value: p.Value})
	}
	return out
}
