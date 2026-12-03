// The system-playbook executors' shared test harness: the claim helpers
// and the delegating-executor fakes (the fake runner binary lives in
// system_e2e_test.go, where the real delegation runs).
package worker

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/pb/workerpb"
	"github.com/noixdev/pulsix/internal/sshconf"
)

// sysJob builds the claimed job the manager ships for a system playbook
// kind, with the kind payload the tests assemble themselves.
func sysJob(t *testing.T, kind, payload string, hostKeys map[string]string) *workerpb.Job {
	t.Helper()
	return &workerpb.Job{
		Id: "01900000-0000-7000-8000-000000000abc", Kind: kind,
		OrgId: "01900000-0000-7000-8000-000000000eee", ZoneId: "01900000-0000-7000-8000-000000000fff",
		HostKeys: hostKeys, KindPayload: payload,
	}
}

// sysPayload marshals a kind payload map.
func sysPayload(t *testing.T, m map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// collector records every event the executor forwards.
type evCollector struct {
	events []*workerpb.RunEvent
	err    error
}

func (c *evCollector) sink(ev *workerpb.RunEvent) error {
	if c.err != nil {
		return c.err
	}
	c.events = append(c.events, ev)
	return nil
}

// captureExecutor is the fake delegate the executor tests shape claims
// against: it records what reached the runner without running anything.
type captureExecutor struct {
	got    *workerpb.Job
	status Status
	stats  map[string]any
	err    error
}

func (f *captureExecutor) Run(_ context.Context, job *workerpb.Job, _ RunEnv, _ func(*workerpb.RunEvent) error) (Status, map[string]any, error) {
	f.got = job
	return f.status, f.stats, f.err
}

// TestSynthRunJobCarriesBastionPins pins the propagation: the system kinds'
// synthetic claims keep the claim's bastion_host_keys/bastion_known_hosts,
// so the runner enforces the pinned hops the playbook dial uses.
func TestSynthRunJobCarriesBastionPins(t *testing.T) {
	orig := &workerpb.Job{
		Id: "j", Kind: "bootstrap",
		BastionHostKeys:   map[string]string{"b1": "SHA256:AAAA"},
		BastionKnownHosts: map[string]string{"b1": "ssh-ed25519 AAAA"},
	}
	doc := map[string]any{"_meta": map[string]any{"hostvars": map[string]any{}}}
	job, err := synthRunJob(orig, "web1", doc, "{}", map[string]string{}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := job.GetBastionHostKeys()["b1"]; got != "SHA256:AAAA" {
		t.Fatalf("bastion_host_keys = %v, want the claim's", job.GetBastionHostKeys())
	}
	if got := job.GetBastionKnownHosts()["b1"]; got != "ssh-ed25519 AAAA" {
		t.Fatalf("bastion_known_hosts = %v, want the claim's keys", job.GetBastionKnownHosts())
	}
}

// TestOneHostInventoryThroughAChain: a host without an address is reached
// by its name as the host's own user, through its hops in order: each
// hop's id names it in the connection and keys its credential, and the
// ProxyJump argument is the renderer's.
func TestOneHostInventoryThroughAChain(t *testing.T) {
	host := sysHost{ID: "h-1", Name: "web-1", Port: 2222, Username: "deploy"}
	hops := []sysHop{
		{ID: "b-1", Address: "jump1.example.test", Port: 22, Username: "j1", Credential: `{"password":"one"}`},
		{ID: "b-2", Address: "jump2.example.test", Port: 2200, Username: "j2", Credential: `{"password":"two"}`},
	}
	doc, connJSON, creds, err := oneHostInventory(host, "", `{"password":"login"}`, hops)
	if err != nil {
		t.Fatal(err)
	}
	vars := doc["_meta"].(map[string]any)["hostvars"].(map[string]any)["web-1"].(map[string]any)
	want := "-o ProxyJump=" + sshconf.ProxyJump([]sshconf.Bastion{
		{Address: "jump1.example.test", Port: 22, Username: "j1"}, {Address: "jump2.example.test", Port: 2200, Username: "j2"},
	})
	if vars["ansible_host"] != "web-1" || vars["ansible_user"] != "deploy" || vars["ansible_port"] != 2222 || vars["ansible_ssh_common_args"] != want {
		t.Fatalf("hostvars = %v; want web-1 as deploy through %q", vars, want)
	}
	var conn struct {
		HostID               string   `json:"host_id"`
		CredentialID         string   `json:"credential_id"`
		Bastions             []string `json:"bastions"`
		BastionCredentialIDs []string `json:"bastion_credential_ids"`
	}
	if err := json.Unmarshal([]byte(connJSON), &conn); err != nil {
		t.Fatal(err)
	}
	if conn.HostID != "h-1" || conn.CredentialID != sysLoginCredKey || !slices.Equal(conn.Bastions, []string{"b-1", "b-2"}) || !slices.Equal(conn.BastionCredentialIDs, []string{"b-1", "b-2"}) {
		t.Fatalf("connection = %+v", conn)
	}
	if len(creds) != 3 || creds["b-1"] != hops[0].Credential || creds["b-2"] != hops[1].Credential || creds[sysLoginCredKey] != `{"password":"login"}` {
		t.Fatalf("credentials = %v", creds)
	}
}

// TestSynthRunJobRefusesAnUnencodableInventory: an inventory that does
// not encode is an error naming it, not an empty claim.
func TestSynthRunJobRefusesAnUnencodableInventory(t *testing.T) {
	_, err := synthRunJob(&workerpb.Job{Id: "j"}, "web-1", map[string]any{"all": make(chan int)}, "{}", nil, nil, "")
	if err == nil || !strings.HasPrefix(err.Error(), "encode inventory: ") {
		t.Fatalf("synthRunJob = %v", err)
	}
}
