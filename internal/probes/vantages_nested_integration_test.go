package probes_test

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/agents"
	"github.com/noixdev/pulsix/internal/app"
	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/hosts"
	"github.com/noixdev/pulsix/internal/probe"
	"github.com/noixdev/pulsix/internal/probes"
	"github.com/noixdev/pulsix/internal/schedule"
)

// TestVantageGroupIncludesChildAgents (backlog 4.1a, fix round 1 I-4): a
// check probed from a parent group's agents is assigned the agent of a
// host that is only in the parent's child group.
func TestVantageGroupIncludesChildAgents(t *testing.T) {
	ctx := context.Background()
	d := testdb.Open(t)
	q := gen.New(d.Pool())
	org, err := q.CreateOrganization(ctx, gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: "vantages-nested", Name: "vantages-nested"})
	if err != nil {
		t.Fatal(err)
	}
	zone, err := q.CreateZone(ctx, gen.CreateZoneParams{ID: uuid.Must(uuid.NewV7()), OrgID: org.ID, Slug: "z", Name: "z"})
	if err != nil {
		t.Fatal(err)
	}
	newHost := func(name string) uuid.UUID {
		t.Helper()
		h, err := q.CreateHost(ctx, gen.CreateHostParams{
			ID: uuid.Must(uuid.NewV7()), OrgID: org.ID, ZoneID: zone.ID, Name: name,
			Address: "127.0.0.1", Monitored: true, Facts: []byte(`{}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		return h.ID
	}
	target, agent := newHost("web"), newHost("probe-1")
	scoped := db.WithOrgScope(ctx, org.ID)
	hostsSvc := hosts.NewService(hosts.NewSQLStore(d), time.Now)
	if _, err := hostsSvc.SetTags(scoped, org.ID, agent, []hosts.Tag{{Key: "role", Value: "probe", Source: hosts.TagSourceManual}}, nil); err != nil {
		t.Fatal(err)
	}
	agentsSvc := agents.NewService(agents.NewSQLStore(d))
	now := time.Now()
	if err := agentsSvc.Register(ctx, agents.Registration{
		OrgID: org.ID, HostID: agent, AgentName: "agent-n", Version: "v1", Serial: "881",
		NotBefore: now, NotAfter: now.Add(24 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if err := agentsSvc.Heartbeat(ctx, "881", agents.HeartbeatReport{Version: "v1", ProbesSupported: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool().Exec(ctx, `UPDATE host_agents SET last_seen = now() WHERE org_id = $1`, org.ID); err != nil {
		t.Fatal(err)
	}

	checksSvc := checks.NewService(checks.NewSQLStore(d),
		checks.WithMatcher(app.NewChecksHostMatcher(hostsSvc)),
		checks.WithHostRoster(app.NewChecksHostRoster(hostsSvc)))
	parent, err := checksSvc.CreateGroup(scoped, org.ID, checks.GroupInput{Name: "probes", Selector: ""})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := checksSvc.CreateGroup(scoped, org.ID, checks.GroupInput{
		Name: "probes / eu", Selector: `role = "probe"`, ParentID: &parent.ID, Mode: checks.ModeIndependent,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := checksSvc.CreateDefinition(scoped, org.ID, checks.DefinitionInput{
		Key: "site", Plugin: checks.PluginHTTP,
		Params:   map[string]any{"url": "http://{address}:9/", "vantage_groups": []any{parent.ID.String()}},
		Interval: time.Minute, Enabled: true, BindingKind: checks.BindingHost, HostID: &target,
	}); err != nil {
		t.Fatal(err)
	}

	runner := probes.NewRunner(probes.Deps{
		Orgs: hostsSvc, Resolver: checksSvc, Hosts: hostsSvc, Recorder: checksSvc,
		Locker: schedule.NewAdvisoryLocker(d.Pool(), probes.AdvisoryKeyProbes),
		Guard:  probe.NewGuardForTest(true, nil),
		Agents: agentsSvc, Groups: checksSvc, Vantages: probes.NewSQLStore(d),
		Tick: 20 * time.Millisecond, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runner.Run(runCtx)
	}()
	defer func() {
		stop()
		<-done
	}()

	deadline := time.Now().Add(15 * time.Second)
	for {
		var assigned uuid.UUID
		err := d.Pool().QueryRow(ctx, `SELECT agent_host_id FROM probe_assignments WHERE target_host_id = $1 AND check_key = 'site'`, target).Scan(&assigned)
		if err == nil {
			if assigned != agent {
				t.Fatalf("assigned %v, want the child group's agent %v", assigned, agent)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no assignment from the parent's child group after 15 s: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
