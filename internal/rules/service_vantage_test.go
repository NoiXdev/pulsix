package rules_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checkplugins"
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
// on a metric of a plugin with agent vantage points — window functions
// included since backlog 3.140 — and a vantage filter that is "manager" or a canonical host id, only on a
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
		}, ""},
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

// TestPerVantageWindowOnEveryVantageMetric (backlog 3.140, R3): every
// numeric metric of a plugin with vantage points has a series per vantage
// (probe_samples), so a window over any of them validates per vantage —
// in the trigger and in the clear condition.
func TestPerVantageWindowOnEveryVantageMetric(t *testing.T) {
	org := uuid.Must(uuid.NewV7())
	svc := rules.NewService(newFakeStore())
	n := 0
	for name, entry := range rules.Catalogue() {
		if entry.Kind != rules.MetricNumeric || !checkplugins.SupportsVantages(entry.CheckKey) {
			continue
		}
		n++
		in := vantageForm()
		in.Metric, in.Form = name, nil
		in.Mode, in.Expression = "expression", fmt.Sprintf("rate(%s, 10m) > 1 and max(%s, 1h) >= min(%s, 2m)", name, name, name)
		if _, err := svc.Create(ctx, org, in); err != nil {
			t.Errorf("per-vantage window on %s: %v", name, err)
		}
	}
	if n == 0 {
		t.Fatal("no numeric metric of a vantage-capable plugin in the catalogue")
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

type fakeVantageHosts struct {
	known map[uuid.UUID]uuid.UUID // host → organization
	err   error
}

func (f fakeVantageHosts) HostInOrg(_ context.Context, orgID, hostID uuid.UUID) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	return f.known[hostID] == orgID, nil
}

// TestRuleVantageHostBelongsToTheOrganization (fix round 1, finding 2): an
// agent vantage must be a host of the rule's organization on create,
// update and check; the manager and every vantage need none; a failing
// lookup is a failure, not a refusal.
func TestRuleVantageHostBelongsToTheOrganization(t *testing.T) {
	org, other := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	mine, foreign := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	hosts := fakeVantageHosts{known: map[uuid.UUID]uuid.UUID{mine: org, foreign: other}}
	svc := rules.NewService(newFakeStore(), rules.WithVantageHosts(hosts))
	with := func(v string) rules.RuleInput { in := vantageForm(); in.Vantage = v; return in }

	for _, v := range []string{"", "manager", mine.String()} {
		if _, err := svc.Create(ctx, org, with(v)); err != nil {
			t.Errorf("vantage %q: %v", v, err)
		}
	}
	created, err := svc.Create(ctx, org, with(""))
	if err != nil {
		t.Fatal(err)
	}
	for name, call := range map[string]func() error{
		"create": func() error { _, err := svc.Create(ctx, org, with(foreign.String())); return err },
		"update": func() error { _, err := svc.Update(ctx, org, created.ID, with(foreign.String())); return err },
		"check":  func() error { _, err := svc.Check(ctx, org, with(foreign.String())); return err },
	} {
		if err := call(); !errors.Is(err, rules.ErrInvalidInput) || !strings.Contains(err.Error(), "no host of this organization") {
			t.Errorf("%s naming a foreign host = %v, want ErrInvalidInput", name, err)
		}
	}
	broken := rules.NewService(newFakeStore(), rules.WithVantageHosts(fakeVantageHosts{err: errors.New("db down")}))
	if _, err := broken.Create(ctx, org, with(mine.String())); err == nil || errors.Is(err, rules.ErrInvalidInput) {
		t.Errorf("a failing lookup = %v, want a plain failure", err)
	}
}
