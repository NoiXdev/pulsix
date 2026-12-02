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
	// AggMax takes the highest item: temperatures.
	AggMax Aggregate = "max"
)

// ParseAggregate reads an Aggregate spelled exactly as one of the constants.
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

// DefaultAggregate is the default fold of metric's items, by its name:
// sum for rates and byte sizes, average for percentages, maximum for
// temperatures. Any other metric — counts above all — returns "", which
// means it has no all-items chart.
func DefaultAggregate(metric string) Aggregate {
	for _, s := range aggregateSuffixes {
		if strings.HasSuffix(metric, s.suffix) {
			return s.agg
		}
	}
	return ""
}

// withAggregates fills each numeric metric's Aggregate from its name where
// the plugin did not set one itself.
func withAggregates(d Descriptor) Descriptor {
	for i, m := range d.Metrics {
		if m.Kind == Numeric && m.Aggregate == "" {
			d.Metrics[i].Aggregate = DefaultAggregate(m.Name)
		}
	}
	return d
}
