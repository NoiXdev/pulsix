package checkplugins

import "strings"

// Aggregate is how the all-items chart (backlog 3.164) folds one metric's
// items into a single line per time bucket.
type Aggregate string

const (
	// AggSum adds the items up: traffic, request rates, sizes.
	AggSum Aggregate = "sum"
	// AggAvg averages them: percentages.
	AggAvg Aggregate = "avg"
	// AggMin takes the lowest item.
	AggMin Aggregate = "min"
	// AggMax takes the highest item: temperatures, capacity percentages.
	AggMax Aggregate = "max"
	// AggNone means the metric has no all-items chart: counts, states
	// carried as numbers, thresholds and other fixed values.
	AggNone Aggregate = "none"
)

// ParseAggregate reads a fold — sum, avg, min or max — spelled exactly as
// its constant; none is not a fold and is refused.
func ParseAggregate(s string) (Aggregate, bool) {
	switch a := Aggregate(s); a {
	case AggSum, AggAvg, AggMin, AggMax:
		return a, true
	}
	return "", false
}

// aggregateSuffixes maps a metric name's ending to its default, checked in
// order. "_bytes_per_s" is covered by "_per_s"; it is listed for the reader.
var aggregateSuffixes = []struct {
	suffix string
	agg    Aggregate
}{
	{"_bytes_per_s", AggSum},
	{"_per_s", AggSum},
	{"_bytes", AggSum},
	{"_bps", AggSum},
	{"_pct", AggAvg},
	{"_percent", AggAvg},
	{"celsius", AggMax},
}

// DefaultAggregate is the fold a metric's name suggests: sum for rates
// and byte sizes, average for percentages, maximum for temperatures, and
// none for anything else — counts above all. It only fills a numeric
// metric whose plugin left MetricSpec.Aggregate empty; a plugin overrides
// it where the name misleads (a capacity percentage, a threshold).
func DefaultAggregate(metric string) Aggregate {
	for _, s := range aggregateSuffixes {
		if strings.HasSuffix(metric, s.suffix) {
			return s.agg
		}
	}
	return AggNone
}

// withAggregates fills each numeric metric's Aggregate from its name where
// the plugin did not set one itself, so every numeric metric leaves the
// registry with an explicit fold or none.
func withAggregates(d Descriptor) Descriptor {
	for i, m := range d.Metrics {
		if m.Kind == Numeric && m.Aggregate == "" {
			d.Metrics[i].Aggregate = DefaultAggregate(m.Name)
		}
	}
	return d
}

// AggregateOf is the descriptors' fold for metric: what the all-items
// chart uses when the caller names none. A metric no plugin declares
// answers none and false; a discrete one none and true.
func AggregateOf(metric string) (Aggregate, bool) {
	for _, d := range All() {
		for _, m := range d.Metrics {
			if m.Name != metric {
				continue
			}
			if m.Aggregate == "" {
				return AggNone, true
			}
			return m.Aggregate, true
		}
	}
	return AggNone, false
}
