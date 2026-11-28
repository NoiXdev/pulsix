package rules

import (
	"context"
	"fmt"
	"slices"

	"github.com/noixdev/pulsix/internal/db/gen"
)

// vantageTuples reads the host's per-vantage readings (probe_current,
// backlog 3.13a) as tuples for the per-vantage rules (backlog 3.77, R6):
// only when the organization has an enabled per-vantage rule — read from
// the batch's memoised rules, so an organization without one costs no
// statement — and only for the host's synthetic checks that still resolve
// an interval, in one read bounded by probe_current's primary key prefix
// (host_id, check_key). Each reading is judged against its check's
// interval and its own time; a vantage tuple is never held (3.9b), and its
// labels never hold a sibling.
func vantageTuples(ctx context.Context, q *gen.Queries, d Due, checkCtx CheckContext, orgRules []Rule) ([]TupleSnapshot, error) {
	if !hasPerVantageRule(orgRules) {
		return nil, nil
	}
	var keys []string
	for key, synthetic := range checkCtx.Synthetic {
		if synthetic && checkCtx.Intervals[key] > 0 {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return nil, nil
	}
	slices.Sort(keys)
	rows, err := q.ListHostProbeCurrent(ctx, gen.ListHostProbeCurrentParams{OrgID: d.OrgID, HostID: d.HostID, CheckKeys: keys})
	if err != nil {
		return nil, fmt.Errorf("list vantage values: %w", err)
	}
	out := make([]TupleSnapshot, 0, len(rows))
	for _, r := range rows {
		t := Tuple{CheckKey: r.CheckKey, Item: r.Item, Metric: r.Metric, Vantage: r.Vantage}
		interval := checkCtx.interval(t, nil)
		if interval <= 0 {
			continue // not asked any more: its stored state, if any, is dropped (vanishedVantages)
		}
		out = append(out, TupleSnapshot{
			Tuple: t, Value: r.Value, Label: r.Label, Err: textOf(r.Error), At: r.At, Interval: interval,
		})
	}
	return out, nil
}

// hasPerVantageRule reports whether any enabled rule judges per vantage.
func hasPerVantageRule(rules []Rule) bool {
	for _, r := range rules {
		if r.Enabled && r.PerVantage {
			return true
		}
	}
	return false
}

func tuplesOf(snaps []TupleSnapshot) []Tuple {
	out := make([]Tuple, len(snaps))
	for i, ts := range snaps {
		out[i] = ts.Tuple
	}
	return out
}

// judgedVantages keeps the vantage readings of the items (check key, item,
// vantage) a per-vantage rule resolves for, every metric of such an item:
// an expression may read a sibling, and an unruled sibling reads ok like
// an unruled combined tuple. The other vantage readings are not judged, so
// they get no state at all — a check probed from ten agents writes no
// fifty rows nobody asked for.
func judgedVantages(snaps []TupleSnapshot, effective []Effective) []TupleSnapshot {
	ruled := map[inputKey]bool{}
	for _, e := range effective {
		if e.Tuple.Vantage != "" && e.Observed {
			ruled[inputKeyOf(e.Tuple)] = true
		}
	}
	out := make([]TupleSnapshot, 0, len(snaps))
	for _, ts := range snaps {
		if ruled[inputKeyOf(ts.Tuple)] {
			out = append(out, ts)
		}
	}
	return out
}
