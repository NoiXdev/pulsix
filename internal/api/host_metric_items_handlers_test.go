package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/db"
)

type metricItemsBody struct {
	Check      string    `json:"check"`
	Metric     string    `json:"metric"`
	Range      string    `json:"range"`
	Mode       string    `json:"mode"`
	Agg        string    `json:"agg"`
	From       time.Time `json:"from"`
	To         time.Time `json:"to"`
	TotalItems int       `json:"total_items"`
	Series     []struct {
		Item   string  `json:"item"`
		Peak   float64 `json:"peak"`
		Points []struct {
			At    time.Time `json:"at"`
			Value float64   `json:"value"`
		} `json:"points"`
	} `json:"series"`
	Points []struct {
		At    time.Time `json:"at"`
		Value float64   `json:"value"`
	} `json:"points"`
}

func (f checksFixture) metricItems(t *testing.T, c *http.Client, host uuid.UUID, query string, want int) metricItemsBody {
	t.Helper()
	resp := requestJSON(t, c, http.MethodGet, f.hostURL(host)+"/metrics/items?"+query, nil)
	if resp.StatusCode != want {
		t.Fatalf("metrics/items?%s = %d %s, want %d", query, resp.StatusCode, mustReadBody(t, resp), want)
	}
	var out metricItemsBody
	if want == http.StatusOK {
		decodeInto(t, resp, &out)
	}
	return out
}

// TestHostMetricItems (backlog 3.164): one metric across every named item
// of a host's check, as an overlay of the top items or one folded line.
func TestHostMetricItems(t *testing.T) {
	f := newChecksFixture(t, "host-metric-items")
	now := time.Now()
	at := now.Add(-2 * time.Minute)
	rx := func(item string, v float64) checks.Observation {
		return checks.Observation{HostID: f.web, CheckKey: "network", Item: item, Metric: "net.rx_bytes_per_s", At: at, Value: floatPtr(v)}
	}
	f.record(t,
		rx("eth0", 10), rx("eth1", 30), rx("eth2", 20), rx("", 999),
		checks.Observation{HostID: f.web, CheckKey: "docker", Item: "web", Metric: "docker.restart_count", At: at, Value: floatPtr(1)},
		checks.Observation{HostID: f.web, CheckKey: "docker", Item: "db", Metric: "docker.restart_count", At: at, Value: floatPtr(2)},
		checks.Observation{HostID: f.web, CheckKey: "postgres", Item: "replica-a", Metric: "pg.replica_lag_bytes", At: at, Value: floatPtr(100)},
		checks.Observation{HostID: f.web, CheckKey: "postgres", Item: "replica-b", Metric: "pg.replica_lag_bytes", At: at, Value: floatPtr(700)},
		checks.Observation{HostID: f.web, CheckKey: "service", Item: "sshd", Metric: "state", At: at, Label: strPtr("active")},
		checks.Observation{HostID: f.web, CheckKey: "service", Item: "cron", Metric: "state", At: at, Label: strPtr("active")},
	)
	base := "check=network&metric=net.rx_bytes_per_s&range=1h"

	t.Run("overlay is the default and keeps the top items by peak", func(t *testing.T) {
		out := f.metricItems(t, f.viewerC, f.web, base, http.StatusOK)
		if out.Mode != "overlay" || out.Check != "network" || out.Metric != "net.rx_bytes_per_s" || out.Range != "1h" || out.Agg != "" {
			t.Fatalf("echo = %+v", out)
		}
		if out.To.Sub(out.From) != time.Hour {
			t.Fatalf("window = %s..%s, want an hour", out.From, out.To)
		}
		if out.TotalItems != 3 || len(out.Series) != 3 || out.Series[0].Item != "eth1" || out.Series[0].Peak != 30 || len(out.Points) != 0 {
			t.Fatalf("overlay = %+v, want eth1, eth2, eth0 and no whole-host line", out)
		}
		limited := f.metricItems(t, f.viewerC, f.web, base+"&limit=2", http.StatusOK)
		if limited.TotalItems != 3 || len(limited.Series) != 2 || limited.Series[1].Item != "eth2" {
			t.Fatalf("limit 2 = %+v, want eth1 and eth2 of 3", limited)
		}
	})

	t.Run("aggregate defaults by metric and takes an explicit fold", func(t *testing.T) {
		out := f.metricItems(t, f.viewerC, f.web, base+"&mode=aggregate", http.StatusOK)
		if out.Mode != "aggregate" || out.Agg != "sum" || out.TotalItems != 3 || len(out.Points) != 1 || out.Points[0].Value != 60 || len(out.Series) != 0 {
			t.Fatalf("default aggregate = %+v, want one bucket summing 60", out)
		}
		out = f.metricItems(t, f.viewerC, f.web, base+"&mode=aggregate&agg=max", http.StatusOK)
		if out.Agg != "max" || len(out.Points) != 1 || out.Points[0].Value != 30 {
			t.Fatalf("max = %+v, want 30", out)
		}
		// The default is the descriptor's, not the name's: a replica's lag
		// bytes would sum by name, but the worst replica is what counts.
		out = f.metricItems(t, f.viewerC, f.web, "check=postgres&metric=pg.replica_lag_bytes&range=1h&mode=aggregate", http.StatusOK)
		if out.Agg != "max" || len(out.Points) != 1 || out.Points[0].Value != 700 {
			t.Fatalf("replica lag = %+v, want the descriptor's max, 700", out)
		}
	})

	// A metric whose descriptor says none has no all-items chart at all,
	// in either mode and whatever fold the caller names (re-review N2).
	t.Run("a metric without an all-items chart is refused", func(t *testing.T) {
		for _, q := range []string{"", "&mode=overlay", "&mode=aggregate", "&mode=aggregate&agg=min"} {
			resp := requestJSON(t, f.viewerC, http.MethodGet, f.hostURL(f.web)+"/metrics/items?check=docker&metric=docker.restart_count&range=1h"+q, nil)
			if body := mustReadBody(t, resp); resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "docker.restart_count") {
				t.Fatalf("restart count%s = %d %s, want 400 naming the metric", q, resp.StatusCode, body)
			}
		}
	})

	t.Run("invalid requests are refused", func(t *testing.T) {
		for _, q := range []string{
			"metric=net.rx_bytes_per_s&range=1h",
			"check=network&range=1h",
			"check=network&metric=net.rx_bytes_per_s&range=2h",
			base + "&mode=stacked",
			base + "&mode=aggregate&agg=median",
			// A metric no descriptor declares has no default fold.
			"check=network&metric=custom.value&range=1h&mode=aggregate",
			base + "&limit=51",
			base + "&limit=-1",
		} {
			f.metricItems(t, f.viewerC, f.web, q, http.StatusBadRequest)
		}
	})

	t.Run("a discrete metric is refused and an unknown one is not found", func(t *testing.T) {
		resp := requestJSON(t, f.viewerC, http.MethodGet, f.hostURL(f.web)+"/metrics/items?check=service&metric=state&range=1h", nil)
		if body := mustReadBody(t, resp); resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "active") {
			t.Fatalf("discrete = %d %s, want 400 naming the label", resp.StatusCode, body)
		}
		f.metricItems(t, f.viewerC, f.web, "check=network&metric=nonsense&range=1h", http.StatusNotFound)
		f.metricItems(t, f.viewerC, f.dbHost, base, http.StatusNotFound)
		f.metricItems(t, f.viewerC, uuid.Must(uuid.NewV7()), base, http.StatusNotFound)
	})

	t.Run("permissions and tenant isolation", func(t *testing.T) {
		f.metricItems(t, f.stranger, f.web, base, http.StatusForbidden)
		otherOwner := f.s.SeedUser("host-metric-items-other@example.test", "correct horse battery")
		otherOrg := f.s.SeedOrg("host-metric-items-other", otherOwner)
		scoped := db.WithOrgScope(context.Background(), otherOrg)
		zones, err := f.s.Deps.Hosts.ListZones(scoped, otherOrg)
		if err != nil || len(zones) == 0 {
			t.Fatalf("zones: %v", err)
		}
		foreign := seedCheckHost(t, f.s, scoped, otherOrg, zones[0].ID, "web-1", "10.9.0.1", true, "web")
		if res, err := f.s.Checks.RecordObservations(scoped, otherOrg, []checks.Observation{
			{HostID: foreign, CheckKey: "network", Item: "eth0", Metric: "net.rx_bytes_per_s", At: at, Value: floatPtr(5)},
		}); err != nil || res.Accepted != 1 {
			t.Fatalf("record foreign: %+v, %v", res, err)
		}
		f.metricItems(t, f.viewerC, foreign, base, http.StatusNotFound)
	})
}

// TestHostMetricItemsSkipNonFinite: a non-finite sample stored before
// ingest refused it never reaches either fold (backlog 3.11c).
func TestHostMetricItemsSkipNonFinite(t *testing.T) {
	f := newChecksFixture(t, "host-metric-items-nonfinite")
	at := time.Now().Add(-2 * time.Minute)
	f.record(t,
		checks.Observation{HostID: f.web, CheckKey: "network", Item: "eth0", Metric: "net.rx_bytes_per_s", At: at, Value: floatPtr(4)},
		checks.Observation{HostID: f.web, CheckKey: "network", Item: "eth1", Metric: "net.rx_bytes_per_s", At: at, Value: floatPtr(6)},
	)
	if _, err := f.s.DB.Pool().Exec(t.Context(),
		`UPDATE check_samples SET value = 'NaN' WHERE host_id = $1 AND item = 'eth1'`, f.web); err != nil {
		t.Fatal(err)
	}
	base := "check=network&metric=net.rx_bytes_per_s&range=1h"
	out := f.metricItems(t, f.viewerC, f.web, base, http.StatusOK)
	if out.TotalItems != 1 || len(out.Series) != 1 || out.Series[0].Item != "eth0" {
		t.Fatalf("overlay = %+v, want eth0 only", out)
	}
	out = f.metricItems(t, f.viewerC, f.web, base+"&mode=aggregate", http.StatusOK)
	if len(out.Points) != 1 || out.Points[0].Value != 4 {
		t.Fatalf("aggregate = %+v, want 4", out)
	}
}
