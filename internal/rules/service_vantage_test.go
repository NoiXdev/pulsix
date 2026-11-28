package rules_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/rules"
)

// vantageForm is an org-wide per-vantage rule: an http response slower
// than 500 ms from any one vantage point (backlog 3.77).
func vantageForm() rules.RuleInput {
	return rules.RuleInput{
		Name: "slow from somewhere", Enabled: true, Scope: rules.ScopeOrg,
		Metric: "http.response_ms", Severity: rules.SeverityWarn, Mode: "form",
		Form:       &rules.Form{Metric: "http.response_ms", Op: ">", Value: 500},
		PerVantage: true,
	}
}

// TestBuildRulePerVantage pins R3, R4 of the 3.77 plan: per_vantage only
// on a metric of a plugin with agent vantage points, no window functions,
// and a vantage filter that is "manager" or a canonical host id, only on a
// per-vantage rule.
func TestBuildRulePerVantage(t *testing.T) {
	org := uuid.Must(uuid.NewV7())
	agent := uuid.Must(uuid.NewV7()).String()
	for _, tt := range []struct {
		name    string
		in      func() rules.RuleInput
		wantErr string // "" accepts
	}{
		{"every vantage", vantageForm, ""},
		{"the manager", func() rules.RuleInput { in := vantageForm(); in.Vantage = "manager"; return in }, ""},
		{"one agent", func() rules.RuleInput { in := vantageForm(); in.Vantage = agent; return in }, ""},
		{"an agent plugin", func() rules.RuleInput {
			in := vantageForm()
			in.Metric, in.Form = "cpu.used_pct", &rules.Form{Metric: "cpu.used_pct", Op: ">", Value: 90}
			return in
		}, "per_vantage"},
		{"snmp", func() rules.RuleInput {
			in := vantageForm()
			in.Metric, in.Form = "snmp.response_ms", &rules.Form{Metric: "snmp.response_ms", Op: ">", Value: 90}
			return in
		}, "per_vantage"},
		{"a window function", func() rules.RuleInput {
			in := vantageForm()
			in.Mode, in.Form, in.Expression = "expression", nil, "avg(http.response_ms, 5m) > 500"
			return in
		}, "window"},
		{"a vantage on a combined rule", func() rules.RuleInput {
			in := vantageForm()
			in.PerVantage, in.Vantage = false, "manager"
			return in
		}, "vantage"},
		{"an upper-case id", func() rules.RuleInput { in := vantageForm(); in.Vantage = strings.ToUpper(agent); return in }, "vantage"},
		{"a name", func() rules.RuleInput { in := vantageForm(); in.Vantage = "frankfurt"; return in }, "vantage"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := rules.NewService(newFakeStore()).Create(ctx, org, tt.in())
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("Create = %v, want accepted", err)
				}
				in := tt.in()
				if !got.PerVantage || got.Vantage != in.Vantage {
					t.Fatalf("stored per_vantage=%v vantage=%q, want true and %q", got.PerVantage, got.Vantage, in.Vantage)
				}
				return
			}
			if !errors.Is(err, rules.ErrInvalidInput) || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Create = %v, want ErrInvalidInput naming %q", err, tt.wantErr)
			}
		})
	}
}

// TestUpdateSeededRuleKeepsPerVantage (R11): a seeded rule judges the
// combined result; making it per vantage is refused, like changing its
// scope.
func TestUpdateSeededRuleKeepsPerVantage(t *testing.T) {
	org, id := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	store := newFakeStore()
	store.seed(rules.Rule{
		ID: id, OrgID: org, Name: "seed http", Enabled: true, Origin: "seed",
		Scope: rules.ScopeOrg, CheckKey: "http", Metric: "http.response_ms",
		Severity: rules.SeverityWarn, Mode: "form", Source: "http.response_ms > 500",
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	})
	_, err := rules.NewService(store).Update(ctx, org, id, vantageForm())
	if !errors.Is(err, rules.ErrInvalidInput) || !strings.Contains(err.Error(), "per-vantage") {
		t.Fatalf("Update = %v, want ErrInvalidInput naming per-vantage", err)
	}
}
