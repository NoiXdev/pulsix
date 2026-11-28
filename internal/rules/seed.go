package rules

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// SeedRules is the starter set every organization gets: visible, editable
// rows, never a default hidden in Go code (the design's own position — an
// operator must be able to see a threshold, change it and delete it, and
// deleting it must mean "no rule", not "silently fall back to a hardcoded
// value"). All thirty-five bind at scope org, in form mode except the one
// Proxmox expression rule (proxmoxSeedRules).
//
// The two script rules (backlog 3.6g) judge the verdict a host-defined
// script reports: crit is critical, warn and unknown are warnings (a script
// that cannot run should be seen; the operator can edit the rule). They
// match nothing on a host without a script check, which is why the script
// plugin itself is not seeded as a check while its rules are.
//
// The two SNMP rules (backlog 3.13d) are the same kind: a device that does
// not answer is critical (snmp.up is 0 only when the device did not
// answer; a refused or misconfigured probe is a collection error, not 0),
// an interface the device's operator switched on but that is not up is a
// warning (admin_down is deliberate and stays quiet). They match nothing
// in an organization without an snmp check.
//
// The seven synthetic-check rules (backlog 3.13b) judge the probes' own
// metrics: http.assertion carries the worst failed web assertion (warn or
// crit, one rule per label), <plugin>.up below 1 means the probe did not
// succeed and is critical. They match nothing in an organization without a
// check of that plugin; upgrading turns an already failing check into an
// alert on the first evaluation (docs/upgrades.md).
//
// The six assertion rules (backlog 3.87) do for tcp, dns and tls what the
// two web assertion rules do for http, and the two snmp assertion rules
// (backlog 3.134) for snmp.
//
// service.state deliberately has no row here, and that is not an
// oversight: backlog 4.3's standing ruling is that the seeded sshd check
// (checks.SeedDefinitions) exists on nearly every host Pulsix manages, but
// on the few where it does not, a default rule here would turn a harmless
// oddity into a 3 a.m. page. An operator who wants to watch a particular
// service adds that rule themselves, deliberately, for the services that
// actually matter to their fleet. Do not "complete" this set by adding
// service.state back in.
//
// This function's return value is used two ways that must never disagree:
// SeedForOrg calls it directly for a newly created organization, and the
// backfill migrations encode the same rows in SQL for organizations that
// already existed — 00045 the first five, 00094 the two script rules,
// 00097 the two SNMP rules, 00104 the seven synthetic-check rules, 00134
// the six assertion rules, 00135 the two snmp assertion rules, 00141 the
// eleven Proxmox VE rules (TestProxmoxRulesMigrationMatchesSeedForOrg). A migration
// cannot call Go code, so keep them
// in sync by hand when either changes (TestRulesBackfillMatchesSeedRules,
// TestScriptRulesMigrationMatchesSeedForOrg and
// TestSNMPRulesMigrationMatchesSeedForOrg and
// TestWebRulesMigrationMatchesSeedForOrg,
// TestAssertionRulesMigrationMatchesSeedForOrg and
// TestSNMPAssertionRulesMigrationMatchesSeedForOrg compare them).
func SeedRules() []RuleInput {
	return append([]RuleInput{
		{
			Name: "Disk usage warning", Enabled: true, Scope: ScopeOrg,
			Metric: "disk.used_pct", Severity: SeverityWarn, Mode: modeForm,
			Form: &Form{Metric: "disk.used_pct", Op: ">=", Value: 85, ClearOp: "<", ClearValue: 80},
		},
		{
			Name: "Disk usage critical", Enabled: true, Scope: ScopeOrg,
			Metric: "disk.used_pct", Severity: SeverityCrit, Mode: modeForm,
			Form: &Form{Metric: "disk.used_pct", Op: ">=", Value: 95, ClearOp: "<", ClearValue: 90},
		},
		{
			Name: "Memory usage warning", Enabled: true, Scope: ScopeOrg,
			Metric: "mem.used_pct", Severity: SeverityWarn, Mode: modeForm,
			Form: &Form{Metric: "mem.used_pct", Op: ">=", Value: 90},
			For:  10 * time.Minute,
		},
		{
			Name: "Memory usage critical", Enabled: true, Scope: ScopeOrg,
			Metric: "mem.used_pct", Severity: SeverityCrit, Mode: modeForm,
			Form: &Form{Metric: "mem.used_pct", Op: ">=", Value: 97},
			For:  5 * time.Minute,
		},
		{
			Name: "CPU usage warning", Enabled: true, Scope: ScopeOrg,
			Metric: "cpu.used_pct", Severity: SeverityWarn, Mode: modeForm,
			Form: &Form{Metric: "cpu.used_pct", Op: ">=", Value: 90},
			For:  15 * time.Minute,
		},
		{
			Name: "Script reports critical", Enabled: true, Scope: ScopeOrg,
			Metric: "script.status", Severity: SeverityCrit, Mode: modeForm,
			Form: &Form{Metric: "script.status", Op: "in", Labels: []string{"crit"}},
		},
		{
			Name: "Script reports warning", Enabled: true, Scope: ScopeOrg,
			Metric: "script.status", Severity: SeverityWarn, Mode: modeForm,
			Form: &Form{Metric: "script.status", Op: "in", Labels: []string{"warn", "unknown"}},
		},
		{
			Name: "SNMP device unreachable", Enabled: true, Scope: ScopeOrg,
			Metric: "snmp.up", Severity: SeverityCrit, Mode: modeForm,
			Form: &Form{Metric: "snmp.up", Op: "<", Value: 1},
		},
		{
			Name: "Interface down", Enabled: true, Scope: ScopeOrg,
			Metric: "snmp.if.status", Severity: SeverityWarn, Mode: modeForm,
			Form: &Form{Metric: "snmp.if.status", Op: "in", Labels: []string{"down"}},
		},
		{
			Name: "Web assertion failed", Enabled: true, Scope: ScopeOrg,
			Metric: "http.assertion", Severity: SeverityWarn, Mode: modeForm,
			Form: &Form{Metric: "http.assertion", Op: "in", Labels: []string{"warn"}},
		},
		{
			Name: "Web assertion failed (critical)", Enabled: true, Scope: ScopeOrg,
			Metric: "http.assertion", Severity: SeverityCrit, Mode: modeForm,
			Form: &Form{Metric: "http.assertion", Op: "in", Labels: []string{"crit"}},
		},
		{
			Name: "Ping check down", Enabled: true, Scope: ScopeOrg,
			Metric: "icmp.up", Severity: SeverityCrit, Mode: modeForm,
			Form: &Form{Metric: "icmp.up", Op: "<", Value: 1},
		},
		{
			Name: "TCP check down", Enabled: true, Scope: ScopeOrg,
			Metric: "tcp.up", Severity: SeverityCrit, Mode: modeForm,
			Form: &Form{Metric: "tcp.up", Op: "<", Value: 1},
		},
		{
			Name: "HTTP check down", Enabled: true, Scope: ScopeOrg,
			Metric: "http.up", Severity: SeverityCrit, Mode: modeForm,
			Form: &Form{Metric: "http.up", Op: "<", Value: 1},
		},
		{
			Name: "TLS check down", Enabled: true, Scope: ScopeOrg,
			Metric: "tls.up", Severity: SeverityCrit, Mode: modeForm,
			Form: &Form{Metric: "tls.up", Op: "<", Value: 1},
		},
		{
			Name: "DNS check down", Enabled: true, Scope: ScopeOrg,
			Metric: "dns.up", Severity: SeverityCrit, Mode: modeForm,
			Form: &Form{Metric: "dns.up", Op: "<", Value: 1},
		},
		assertionRule("TCP assertion failed", "tcp", SeverityWarn),
		assertionRule("TCP assertion failed (critical)", "tcp", SeverityCrit),
		assertionRule("DNS assertion failed", "dns", SeverityWarn),
		assertionRule("DNS assertion failed (critical)", "dns", SeverityCrit),
		assertionRule("TLS assertion failed", "tls", SeverityWarn),
		assertionRule("TLS assertion failed (critical)", "tls", SeverityCrit),
		assertionRule("SNMP assertion failed", "snmp", SeverityWarn),
		assertionRule("SNMP assertion failed (critical)", "snmp", SeverityCrit),
	}, proxmoxSeedRules()...)
}

// proxmoxSeedRules are the Proxmox VE defaults (backlog 3.133a, spec
// "Default alerts"). Each node judges its own pve.* tuples with them like
// any other rule; internal/alerts merges what concerns the cluster into one
// alert per cluster (its cluster.go). They match nothing in an organization
// without a proxmox check. Two deliberate gaps: pending updates are shown,
// not alerted on, and no rule reads pve.version, which the first round
// after an agent start does not have yet. "HA error" counts only guests
// whose HA state is error (fence and recovery are not counted). A guest
// that never had a backup reports no backup age and raises nothing.
//
// "Guest not running" is the one seeded expression rule: it judges
// pve.status and needs its sibling pve.should_run, two metrics the form
// editor cannot hold.
func proxmoxSeedRules() []RuleInput {
	lt1 := func(name, metric string) RuleInput {
		return RuleInput{
			Name: name, Enabled: true, Scope: ScopeOrg, Metric: metric, Severity: SeverityCrit, Mode: modeForm,
			Form: &Form{Metric: metric, Op: "<", Value: 1},
		}
	}
	return []RuleInput{
		lt1("Proxmox cluster not quorate", "pve.quorate"),
		lt1("Proxmox node offline", "pve.online"),
		lt1("Proxmox storage not active", "pve.active"),
		{
			Name: "Proxmox storage usage warning", Enabled: true, Scope: ScopeOrg,
			Metric: "pve.used_pct", Severity: SeverityWarn, Mode: modeForm,
			Form: &Form{Metric: "pve.used_pct", Op: ">=", Value: 85, ClearOp: "<", ClearValue: 80},
		},
		{
			Name: "Proxmox storage usage critical", Enabled: true, Scope: ScopeOrg,
			Metric: "pve.used_pct", Severity: SeverityCrit, Mode: modeForm,
			Form: &Form{Metric: "pve.used_pct", Op: ">=", Value: 95, ClearOp: "<", ClearValue: 90},
		},
		{
			Name: "Proxmox guest not running", Enabled: true, Scope: ScopeOrg,
			Metric: "pve.status", Severity: SeverityCrit, Mode: modeExpression,
			Expression: `pve.status != "running" and pve.should_run == 1`,
		},
		{
			Name: "Proxmox backup too old", Enabled: true, Scope: ScopeOrg,
			Metric: "pve.backup_age_seconds", Severity: SeverityWarn, Mode: modeForm,
			Form: &Form{Metric: "pve.backup_age_seconds", Op: ">", Value: 2 * 24 * 3600},
		},
		{
			Name: "Proxmox HA error", Enabled: true, Scope: ScopeOrg,
			Metric: "pve.ha_errors", Severity: SeverityCrit, Mode: modeForm,
			Form: &Form{Metric: "pve.ha_errors", Op: ">", Value: 0},
		},
		{
			Name: "Ceph health warning", Enabled: true, Scope: ScopeOrg,
			Metric: "pve.ceph_health", Severity: SeverityWarn, Mode: modeForm,
			Form: &Form{Metric: "pve.ceph_health", Op: "in", Labels: []string{"HEALTH_WARN"}},
		},
		{
			Name: "Ceph health error", Enabled: true, Scope: ScopeOrg,
			Metric: "pve.ceph_health", Severity: SeverityCrit, Mode: modeForm,
			Form: &Form{Metric: "pve.ceph_health", Op: "in", Labels: []string{"HEALTH_ERR"}},
		},
		{
			Name: "Proxmox replication failed", Enabled: true, Scope: ScopeOrg,
			Metric: "pve.replication_fail_count", Severity: SeverityCrit, Mode: modeForm,
			Form: &Form{Metric: "pve.replication_fail_count", Op: ">", Value: 0},
		},
	}
}

// assertionRule is the seed rule that alerts at sev when an assertion of
// plugin reports that severity (backlog 3.87, 3.134): <plugin>.assertion carries
// pass, or a failed entry's severity.
func assertionRule(name, plugin string, sev Severity) RuleInput {
	metric := plugin + ".assertion"
	return RuleInput{
		Name: name, Enabled: true, Scope: ScopeOrg,
		Metric: metric, Severity: sev, Mode: modeForm,
		Form: &Form{Metric: metric, Op: "in", Labels: []string{string(sev)}},
	}
}

// SeedForOrg writes orgID's seed set (SeedRules), each row stamped origin =
// "seed". It is wired as tenancy's OrgCreatedHook by internal/app
// (app.ChainOrgCreatedHooks), run right after checks.Service.SeedForOrg —
// a later, sequential step in the same chained hook, not inside the same
// transaction (see tenancy.OrgCreatedHook's own doc comment for why a
// hook runs post-commit rather than inside CreateOrg's transaction).
//
// A failure partway through (the store rejecting one row, a lost
// connection) is reported rather than silently leaving a partial seed set:
// CreateOrg propagates the error like any other hook failure, and the
// organization is left for an operator or a retry to notice and repair,
// rather than this call quietly leaving whatever it managed to write in
// place.
func (s *Service) SeedForOrg(ctx context.Context, orgID uuid.UUID) error {
	for _, in := range SeedRules() {
		if _, err := s.createRule(ctx, orgID, in, originSeed); err != nil {
			return fmt.Errorf("seed rule %q: %w", in.Name, err)
		}
	}
	return nil
}
