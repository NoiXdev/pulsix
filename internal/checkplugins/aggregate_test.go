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
		{"docker.restart_count", checkplugins.AggNone},
		{"zfs.errors_read", checkplugins.AggNone},
		{"cpu.load1", checkplugins.AggNone},
		{"http.response_ms", checkplugins.AggNone},
		{"", checkplugins.AggNone},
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

// TestNumericMetricsCarryAnAggregate: the descriptors are the one source
// of the all-items fold. Every numeric metric ends up with an explicit
// value — a fold or none — whether its plugin set one or the name filled
// it in; a discrete metric carries none at all.
func TestNumericMetricsCarryAnAggregate(t *testing.T) {
	for _, d := range checkplugins.All() {
		for _, m := range d.Metrics {
			switch {
			case m.Kind == checkplugins.Discrete && m.Aggregate != "":
				t.Errorf("%s %s: discrete metric carries aggregate %q", d.Name, m.Name, m.Aggregate)
			case m.Kind == checkplugins.Numeric && m.Aggregate != checkplugins.AggNone:
				if _, ok := checkplugins.ParseAggregate(string(m.Aggregate)); !ok {
					t.Errorf("%s %s: aggregate %q is neither a fold nor none", d.Name, m.Name, m.Aggregate)
				}
			}
		}
	}
}

// TestAggregateOverrides pins the plugins' own choices where the name
// would mislead (backlog 3.164 review): capacity percentages show the
// fullest item, thresholds and fixed sizes have no chart, the worst
// replica's lag and the failing disk's spare are what an operator needs.
func TestAggregateOverrides(t *testing.T) {
	want := map[string]checkplugins.Aggregate{
		"pg.replica_lag_bytes":           checkplugins.AggMax,
		"pg.replica_lag_seconds":         checkplugins.AggMax,
		"temp.high_celsius":              checkplugins.AggNone,
		"temp.critical_celsius":          checkplugins.AggNone,
		"temp.celsius":                   checkplugins.AggMax,
		"disk.used_pct":                  checkplugins.AggMax,
		"disk.inodes_used_pct":           checkplugins.AggMax,
		"zfs.capacity_pct":               checkplugins.AggMax,
		"zfs.fragmentation_pct":          checkplugins.AggMax,
		"zfs.size_bytes":                 checkplugins.AggNone,
		"zfs.errors_read":                checkplugins.AggMax,
		"zfs.errors_write":               checkplugins.AggMax,
		"zfs.errors_checksum":            checkplugins.AggMax,
		"zfs.data_errors":                checkplugins.AggMax,
		"pve.used_pct":                   checkplugins.AggMax,
		"pve.memory_pct":                 checkplugins.AggMax,
		"pve.cpu_pct":                    checkplugins.AggAvg,
		"pve.total_bytes":                checkplugins.AggNone,
		"smart.nvme_percentage_used":     checkplugins.AggMax,
		"smart.nvme_available_spare_pct": checkplugins.AggMin,
		"smart.power_on_hours":           checkplugins.AggNone,
		"smart.reallocated_sectors":      checkplugins.AggMax,
		"smart.pending_sectors":          checkplugins.AggMax,
		"smart.offline_uncorrectable":    checkplugins.AggMax,
		"smart.nvme_media_errors":        checkplugins.AggMax,
		"docker.memory_percent":          checkplugins.AggMax,
		"docker.cpu_percent":             checkplugins.AggAvg,
		"docker.restart_count":           checkplugins.AggNone,
		"docker.exit_code":               checkplugins.AggNone,
		"raid.devices_total":             checkplugins.AggNone,
		"raid.devices_active":            checkplugins.AggNone,
		"raid.devices_failed":            checkplugins.AggNone,
		"redis.memory_max_bytes":         checkplugins.AggNone,
		"snmp.if.errors":                 checkplugins.AggSum,
		"net.rx_bytes_per_s":             checkplugins.AggSum,
	}
	for metric, agg := range want {
		if got, ok := checkplugins.AggregateOf(metric); !ok || got != agg {
			t.Errorf("AggregateOf(%q) = %q, %v, want %q", metric, got, ok, agg)
		}
	}
	if got, ok := checkplugins.AggregateOf("custom.thing_pct"); ok || got != checkplugins.AggNone {
		t.Errorf("AggregateOf(unknown) = %q, %v, want none, false", got, ok)
	}
	if got, ok := checkplugins.AggregateOf("docker.state"); !ok || got != checkplugins.AggNone {
		t.Errorf("AggregateOf(discrete) = %q, %v, want none, true", got, ok)
	}
}
