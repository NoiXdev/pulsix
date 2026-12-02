package checkplugins_test

import (
	"testing"

	"github.com/noixdev/pulsix/internal/checkplugins"
)

// TestDefaultAggregate pins the all-items chart's default per metric name
// (backlog 3.164): rates and sizes add up, percentages average, temperatures
// show the hottest item, and everything else — counts above all — has no
// all-items chart at all.
func TestDefaultAggregate(t *testing.T) {
	cases := []struct {
		metric string
		want   checkplugins.Aggregate
	}{
		{"net.rx_bytes_per_s", checkplugins.AggSum},
		{"nginx.requests_per_s", checkplugins.AggSum},
		{"disk.free_bytes", checkplugins.AggSum},
		{"snmp.if.in_bps", checkplugins.AggSum},
		{"disk.used_pct", checkplugins.AggAvg},
		{"docker.cpu_percent", checkplugins.AggAvg},
		{"temp.celsius", checkplugins.AggMax},
		{"smart.temperature_celsius", checkplugins.AggMax},
		{"docker.restart_count", ""},
		{"zfs.errors_read", ""},
		{"cpu.load1", ""},
		{"http.response_ms", ""},
		{"", ""},
	}
	for _, c := range cases {
		if got := checkplugins.DefaultAggregate(c.metric); got != c.want {
			t.Errorf("DefaultAggregate(%q) = %q, want %q", c.metric, got, c.want)
		}
	}
}

func TestParseAggregate(t *testing.T) {
	for _, s := range []string{"sum", "avg", "min", "max"} {
		if a, ok := checkplugins.ParseAggregate(s); !ok || string(a) != s {
			t.Errorf("ParseAggregate(%q) = %q, %v", s, a, ok)
		}
	}
	for _, s := range []string{"", "SUM", "median"} {
		if _, ok := checkplugins.ParseAggregate(s); ok {
			t.Errorf("ParseAggregate(%q) accepted", s)
		}
	}
}

// TestNumericMetricsCarryTheirDefault: the descriptors carry the default
// for the SPA, on numeric metrics only.
func TestNumericMetricsCarryTheirDefault(t *testing.T) {
	for _, d := range checkplugins.All() {
		for _, m := range d.Metrics {
			want := checkplugins.Aggregate("")
			if m.Kind == checkplugins.Numeric {
				want = checkplugins.DefaultAggregate(m.Name)
			}
			if m.Aggregate != want {
				t.Errorf("%s %s: aggregate %q, want %q", d.Name, m.Name, m.Aggregate, want)
			}
		}
	}
	d, _ := checkplugins.Get("network")
	if d.Metrics[0].Aggregate != checkplugins.AggSum {
		t.Errorf("Get(network) %s aggregate = %q, want sum", d.Metrics[0].Name, d.Metrics[0].Aggregate)
	}
}
