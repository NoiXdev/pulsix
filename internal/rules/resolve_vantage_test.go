package rules_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/rules"
)

// winners maps each effective tuple to its winning rule's id, for one
// severity.
func winners(effective []rules.Effective) map[rules.Tuple]uuid.UUID {
	out := map[rules.Tuple]uuid.UUID{}
	for _, e := range effective {
		out[e.Tuple] = e.Winner.ID
	}
	return out
}

// TestResolvePerVantageRulesJudgeOnlyVantageTuples (backlog 3.77, R1): a
// combined rule never reaches a vantage tuple and a per-vantage rule never
// reaches the combined one, at every scope; a vantage filter narrows the
// per-vantage rule to its vantage.
func TestResolvePerVantageRulesJudgeOnlyVantageTuples(t *testing.T) {
	host := uuid.Must(uuid.NewV7())
	agent := uuid.Must(uuid.NewV7()).String()
	combined := rules.Tuple{CheckKey: "web", Metric: "http.response_ms"}
	fromManager := rules.Tuple{CheckKey: "web", Metric: "http.response_ms", Vantage: "manager"}
	fromAgent := rules.Tuple{CheckKey: "web", Metric: "http.response_ms", Vantage: agent}
	hc := rules.HostContext{HostID: host, Tuples: []rules.Tuple{combined, fromManager, fromAgent}}

	plain := baseRule("http", "http.response_ms", rules.SeverityWarn)
	every := baseRule("http", "http.response_ms", rules.SeverityWarn)
	every.PerVantage = true
	every.Scope, every.HostID = rules.ScopeHost, &host
	got := winners(rules.Resolve([]rules.Rule{plain, every}, hc))
	if got[combined] != plain.ID || got[fromManager] != every.ID || got[fromAgent] != every.ID || len(got) != 3 {
		t.Fatalf("winners = %v, want the combined rule on the combined tuple and the per-vantage one on both vantages", got)
	}

	onlyAgent := baseRule("http", "http.response_ms", rules.SeverityWarn)
	onlyAgent.PerVantage, onlyAgent.Vantage = true, agent
	got = winners(rules.Resolve([]rules.Rule{onlyAgent}, hc))
	if len(got) != 1 || got[fromAgent] != onlyAgent.ID {
		t.Fatalf("winners = %v, want the filtered rule on the agent's tuple alone", got)
	}

	item := baseRule("http", "http.response_ms", rules.SeverityWarn)
	item.Scope, item.HostID, item.Item, item.ItemCheckKey = rules.ScopeItem, &host, "home", "web"
	item.PerVantage = true
	itemTuples := []rules.Tuple{
		{CheckKey: "web", Item: "home", Metric: "http.response_ms"},
		{CheckKey: "web", Item: "home", Metric: "http.response_ms", Vantage: agent},
	}
	got = winners(rules.Resolve([]rules.Rule{item}, rules.HostContext{HostID: host, Tuples: itemTuples}))
	if len(got) != 1 || got[itemTuples[1]] != item.ID {
		t.Fatalf("winners = %v, want the per-vantage item rule on the vantage tuple alone", got)
	}
}

// TestResolveVantageFilterBeatsUnfilteredAtSameScope (R2): at one scope
// the rule naming the vantage wins, whatever the age.
func TestResolveVantageFilterBeatsUnfilteredAtSameScope(t *testing.T) {
	host := uuid.Must(uuid.NewV7())
	tuple := rules.Tuple{CheckKey: "web", Metric: "http.response_ms", Vantage: "manager"}
	older := baseRule("http", "http.response_ms", rules.SeverityWarn)
	older.PerVantage = true
	newer := baseRule("http", "http.response_ms", rules.SeverityWarn)
	newer.PerVantage, newer.Vantage, newer.CreatedAt = true, "manager", fixedTime(2)
	got := rules.Resolve([]rules.Rule{older, newer}, rules.HostContext{HostID: host, Tuples: []rules.Tuple{tuple}})
	if len(got) != 1 || got[0].Winner.ID != newer.ID || len(got[0].Shadowed) != 1 {
		t.Fatalf("got %+v, want the manager rule to win over the older rule for every vantage", got)
	}
}

// TestResolveScopeBeatsVantageFilter (R2): a host rule for every vantage
// beats an org rule for one.
func TestResolveScopeBeatsVantageFilter(t *testing.T) {
	host := uuid.Must(uuid.NewV7())
	tuple := rules.Tuple{CheckKey: "web", Metric: "http.response_ms", Vantage: "manager"}
	org := baseRule("http", "http.response_ms", rules.SeverityWarn)
	org.PerVantage, org.Vantage = true, "manager"
	hostRule := baseRule("http", "http.response_ms", rules.SeverityWarn)
	hostRule.PerVantage, hostRule.Scope, hostRule.HostID, hostRule.CreatedAt = true, rules.ScopeHost, &host, fixedTime(2)
	got := rules.Resolve([]rules.Rule{org, hostRule}, rules.HostContext{HostID: host, Tuples: []rules.Tuple{tuple}})
	if len(got) != 1 || got[0].Winner.ID != hostRule.ID {
		t.Fatalf("got %+v, want the host rule to win", got)
	}
}

// TestResolvePerVantageItemRuleUnobserved: a per-vantage item rule naming
// a vantage that does not report is listed unobserved on that vantage's
// tuple; one for every vantage names no tuple and is not listed, so it can
// never judge the combined tuple.
func TestResolvePerVantageItemRuleUnobserved(t *testing.T) {
	host := uuid.Must(uuid.NewV7())
	filtered := baseRule("http", "http.response_ms", rules.SeverityWarn)
	filtered.Scope, filtered.HostID, filtered.Item = rules.ScopeItem, &host, "home"
	filtered.PerVantage, filtered.Vantage = true, "manager"
	every := filtered
	every.ID, every.Vantage = uuid.Must(uuid.NewV7()), ""
	got := rules.Resolve([]rules.Rule{filtered, every}, rules.HostContext{HostID: host})
	want := rules.Tuple{CheckKey: "http", Item: "home", Metric: "http.response_ms", Vantage: "manager"}
	if len(got) != 1 || got[0].Tuple != want || got[0].Observed || got[0].Winner.ID != filtered.ID {
		t.Fatalf("got %+v, want only the filtered rule, unobserved on %+v", got, want)
	}
}
