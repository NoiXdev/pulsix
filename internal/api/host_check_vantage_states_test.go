package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

// TestHostChecksVantageStates (backlog 3.77, R10): a vantage's values carry
// the per-vantage verdict on them, and each vantage its worst; a vantage
// nothing judges carries none; the check's combined values keep their own
// (here none, so null) and never take a vantage's.
func TestHostChecksVantageStates(t *testing.T) {
	f, at := vantageFixture(t, "host-check-vantage-states")
	since := at.Add(-5 * time.Minute)
	if _, err := f.s.DB.Pool().Exec(context.Background(), `
		INSERT INTO check_states (org_id, host_id, check_key, metric, vantage, state, since, evaluated_at, flapping)
		VALUES ($1, $2, 'site', 'tcp.connect_ms', $3, 'crit', $4, $5, true),
		       ($1, $2, 'site', 'tcp.up', $3, 'ok', $4, $5, false)`,
		f.orgID, f.web, f.dbHost.String(), since, at); err != nil {
		t.Fatal(err)
	}

	resp := requestJSON(t, f.viewerC, http.MethodGet, f.hostURL(f.web)+"/checks", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("host checks = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	type value struct {
		Metric   string     `json:"metric"`
		State    *string    `json:"state"`
		Since    *time.Time `json:"since"`
		Flapping bool       `json:"flapping"`
	}
	type vantage struct {
		Vantage      string  `json:"vantage"`
		State        *string `json:"state"`
		Observations []value `json:"observations"`
	}
	var body struct {
		Checks []struct {
			Key      string    `json:"key"`
			Values   []value   `json:"values"`
			Vantages []vantage `json:"vantages"`
		} `json:"checks"`
	}
	decodeInto(t, resp, &body)
	for _, c := range body.Checks {
		if c.Key != "site" {
			continue
		}
		for _, v := range c.Values {
			if v.State != nil {
				t.Errorf("combined %s state = %q, want none: a vantage's state is not the check's", v.Metric, *v.State)
			}
		}
		for _, v := range c.Vantages {
			switch v.Vantage {
			case f.dbHost.String():
				if v.State == nil || *v.State != "crit" {
					t.Errorf("db-1 vantage state = %v, want crit", v.State)
				}
				for _, o := range v.Observations {
					want := map[string]string{"tcp.connect_ms": "crit", "tcp.up": "ok"}[o.Metric]
					if o.State == nil || *o.State != want || o.Since == nil || !o.Since.Equal(since) {
						t.Errorf("db-1 %s = %+v, want %s since %s", o.Metric, o, want, since)
					}
					if o.Flapping != (o.Metric == "tcp.connect_ms") {
						t.Errorf("db-1 %s flapping = %v", o.Metric, o.Flapping)
					}
				}
			default:
				if v.State != nil {
					t.Errorf("vantage %s state = %q, want none: nothing judges it", v.Vantage, *v.State)
				}
				for _, o := range v.Observations {
					if o.State != nil {
						raw, _ := json.Marshal(o)
						t.Errorf("vantage %s value %s, want no state", v.Vantage, raw)
					}
				}
			}
		}
		return
	}
	t.Fatal("no site check in the response")
}
