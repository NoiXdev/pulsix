package notify

import (
	"strings"
	"testing"
)

// TestAlertSubjectTextNamesTheVantage (backlog 3.77, R9): a per-vantage
// alert's line says where it was seen from — the agent's host name, or the
// Pulsix server for the manager — defused like every other text a host
// chose; a combined alert's line is unchanged.
func TestAlertSubjectTextNamesTheVantage(t *testing.T) {
	base := AlertItem{CheckKey: "web", Metric: "http.response_ms", Severity: "warn", Event: "opened"}
	for _, tc := range []struct {
		name          string
		vantage, from string
		want          string
	}{
		{"combined", "", "", "web http.response_ms"},
		{"the manager", "manager", "", "web http.response_ms from the Pulsix server"},
		{"an agent", "0198f0a2-0000-7000-8000-000000000001", "probe-fra", "web http.response_ms from probe-fra"},
		{"an agent without a name", "0198f0a2-0000-7000-8000-000000000001", "", "web http.response_ms from 0198f0a2-0000-7000-8000-000000000001"},
		{"a hostile name", "0198f0a2-0000-7000-8000-000000000001", "@everyone\nx", "web http.response_ms from \uFF20everyone\uFFFDx"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			it := base
			it.Vantage, it.VantageName = tc.vantage, tc.from
			if got := alertSubjectText(it); got != tc.want {
				t.Fatalf("alertSubjectText = %q, want %q", got, tc.want)
			}
			if !strings.Contains(alertItemsText([]AlertItem{it}), tc.want) {
				t.Fatalf("alertItemsText lacks %q", tc.want)
			}
		})
	}
}
