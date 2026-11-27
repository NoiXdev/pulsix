package alerts

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/rules"
)

var (
	tCluster = uuid.MustParse("00000000-0000-4000-8000-0000000000c1")
	tHostA   = uuid.MustParse("00000000-0000-4000-8000-0000000000a1")
	tHostB   = uuid.MustParse("00000000-0000-4000-8000-0000000000b1")
	tHostC   = uuid.MustParse("00000000-0000-4000-8000-0000000000d1")
	tNow     = time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
)

func f64(v float64) *float64 { return &v }
func str(s string) *string   { return &s }

func TestClassifyTuple(t *testing.T) {
	node := NodeContext{ClusterID: tCluster, CheckKey: "proxmox", Storages: map[string]bool{"local": false, "nfs": true}}
	notNode := NodeContext{}
	tests := []struct {
		name string
		node NodeContext
		t    rules.Tuple
		want tupleHome
	}{
		{"another plugin stays the host's", node, rules.Tuple{CheckKey: "disk", Item: "/", Metric: "disk.used_pct"}, homeHost},
		{"the node item stays the host's", node, rules.Tuple{CheckKey: "proxmox", Item: "node", Metric: "pve.cpu_pct"}, homeHost},
		{"quorum is the cluster's", node, rules.Tuple{CheckKey: "proxmox", Item: "cluster", Metric: "pve.quorate"}, homeCluster},
		{"a guest is the cluster's", node, rules.Tuple{CheckKey: "proxmox", Item: "qemu/100", Metric: "pve.status"}, homeCluster},
		{"a container is the cluster's", node, rules.Tuple{CheckKey: "proxmox", Item: "lxc/200", Metric: "pve.backup_age_seconds"}, homeCluster},
		{"a replication job is the cluster's", node, rules.Tuple{CheckKey: "proxmox", Item: "replication/100-0", Metric: "pve.replication_fail_count"}, homeCluster},
		{"a member is merged", node, rules.Tuple{CheckKey: "proxmox", Item: "member/pve2", Metric: "pve.online"}, homeCluster},
		{"a shared storage's usage is the cluster's", node, rules.Tuple{CheckKey: "proxmox", Item: "storage/nfs", Metric: "pve.used_pct"}, homeCluster},
		{"a shared storage not active is the node's", node, rules.Tuple{CheckKey: "proxmox", Item: "storage/nfs", Metric: "pve.active"}, homeHost},
		{"a local storage is the node's", node, rules.Tuple{CheckKey: "proxmox", Item: "storage/local", Metric: "pve.used_pct"}, homeHost},
		{"a storage the inventory does not list yet waits", node, rules.Tuple{CheckKey: "proxmox", Item: "storage/new", Metric: "pve.used_pct"}, homeWait},
		{"a guest on a host that is no node yet waits", notNode, rules.Tuple{CheckKey: "proxmox", Item: "qemu/100", Metric: "pve.status"}, homeWait},
		{"a storage on a host that is no node yet waits", notNode, rules.Tuple{CheckKey: "proxmox", Item: "storage/local", Metric: "pve.used_pct"}, homeWait},
		{"not a node: the node item stays the host's", notNode, rules.Tuple{CheckKey: "proxmox", Item: "node", Metric: "pve.version"}, homeHost},
		{"a guest under another check key waits", node, rules.Tuple{CheckKey: "pve-2", Item: "qemu/100", Metric: "pve.status"}, homeWait},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := classify(tc.t, tc.node); got != tc.want {
				t.Fatalf("classify(%+v) = %v, want %v", tc.t, got, tc.want)
			}
		})
	}
}

func TestSplitMergedLeavesTheHostItsOwnTuples(t *testing.T) {
	node := NodeContext{ClusterID: tCluster, CheckKey: "proxmox", Storages: map[string]bool{}}
	disk := rules.Tuple{CheckKey: "disk", Item: "/", Metric: "disk.used_pct"}
	quorum := rules.Tuple{CheckKey: "proxmox", Item: "cluster", Metric: "pve.quorate"}
	guest := rules.Tuple{CheckKey: "proxmox", Item: "qemu/100", Metric: "pve.status"}
	gone := rules.Tuple{CheckKey: "proxmox", Item: "lxc/200", Metric: "pve.status"}
	in := rules.AlertInput{
		HostID: tHostA, At: tNow,
		States: []rules.TupleState{
			{Tuple: disk, State: rules.StateCrit},
			{Tuple: quorum, State: rules.StateCrit},
			{Tuple: guest, State: rules.StateOK},
		},
		Unmeasured: []rules.Tuple{gone},
	}
	own, keys := splitMerged(in, node)
	if len(own.States) != 1 || own.States[0].Tuple != disk {
		t.Fatalf("host states = %+v, want only the disk", own.States)
	}
	// Merged tuples join Unmeasured, so a host alert left on one closes.
	if len(own.Unmeasured) != 3 {
		t.Fatalf("host unmeasured = %+v, want the guest, the quorum and the gone container", own.Unmeasured)
	}
	if len(keys) != 1 || keys[0] != subjectKey("cluster", "pve.quorate") {
		t.Fatalf("merged keys = %q, want only the bad quorum", keys)
	}
	if len(in.States) != 3 {
		t.Fatal("splitMerged changed its input")
	}
}

func reporter(host uuid.UUID, node, item, metric string, st rules.State) Reporter {
	return Reporter{HostID: host, Node: node, Item: item, Metric: metric, State: st, Since: tNow.Add(-time.Minute)}
}

func clusterSubject(item, metric string) Subject {
	return Subject{ClusterID: tCluster, Scope: ScopeTuple, CheckKey: MergedCheckKey, Item: item, Metric: metric}
}

func openMerged(sub Subject, sev rules.State) Alert {
	return Alert{ID: uuid.Must(uuid.NewV7()), Subject: sub, Severity: sev, Peak: sev}
}

func TestReconcileClusterOpensOnceForManyReporters(t *testing.T) {
	q := func(h uuid.UUID, n string, v float64, st rules.State) Reporter {
		r := reporter(h, n, "cluster", "pve.quorate", st)
		r.Value = f64(v)
		return r
	}
	in := ClusterInput{ClusterID: tCluster, At: tNow, Reporters: []Reporter{
		q(tHostA, "pve1", 1, rules.StateOK), q(tHostB, "pve2", 0, rules.StateCrit), q(tHostC, "pve3", 0, rules.StateCrit),
	}}
	in.Reporters[2].Since = tNow.Add(-3 * time.Minute)
	v := ReconcileCluster(in)
	if len(v.Actions) != 1 {
		t.Fatalf("actions = %+v, want one opening", v.Actions)
	}
	a := v.Actions[0]
	if a.Kind != ActionOpen || a.Severity != rules.StateCrit || a.Subject != clusterSubject("cluster", "pve.quorate") {
		t.Fatalf("action = %+v, want a crit opening on the cluster", a)
	}
	if !a.At.Equal(tNow.Add(-3 * time.Minute)) {
		t.Fatalf("opened at %s, want the earliest crit reporter's since", a.At)
	}
	if a.Detail != "pve2: crit (0) · pve3: crit (0) · pve1: ok (1)" {
		t.Fatalf("detail = %q", a.Detail)
	}
	if a.Flapping {
		t.Fatal("opened as flapping with no reporter flapping")
	}
	// Fix round 1, N1: a reporter that flaps opens the alert flapping.
	in.Reporters[0].Flapping = true
	if v := ReconcileCluster(in); len(v.Actions) != 1 || !v.Actions[0].Flapping {
		t.Fatalf("actions = %+v, want an opening that carries the flap", v.Actions)
	}
}

func TestReconcileClusterSeverityFollowsTheWorstReporter(t *testing.T) {
	sub := clusterSubject("storage/nfs", "pve.used_pct")
	open := openMerged(sub, rules.StateWarn)
	r1 := reporter(tHostA, "pve1", "storage/nfs", "pve.used_pct", rules.StateCrit)
	r1.Shared = true
	r2 := reporter(tHostB, "pve2", "storage/nfs", "pve.used_pct", rules.StateWarn)
	r2.Shared = true
	v := ReconcileCluster(ClusterInput{ClusterID: tCluster, At: tNow, Reporters: []Reporter{r1, r2}, Open: []Alert{open}})
	if len(v.Actions) != 1 || v.Actions[0].Kind != ActionSeverity || v.Actions[0].Severity != rules.StateCrit || v.Actions[0].AlertID != open.ID {
		t.Fatalf("actions = %+v, want the alert raised to crit", v.Actions)
	}
	if !strings.HasPrefix(v.Actions[0].Detail, "pve1: crit") {
		t.Fatalf("detail = %q", v.Actions[0].Detail)
	}
}

func TestReconcileClusterLocalStorageIsNotMerged(t *testing.T) {
	r := reporter(tHostA, "pve1", "storage/local", "pve.used_pct", rules.StateCrit)
	if v := ReconcileCluster(ClusterInput{ClusterID: tCluster, At: tNow, Reporters: []Reporter{r}}); len(v.Actions) != 0 {
		t.Fatalf("actions = %+v, want none for a local storage", v.Actions)
	}
}

func TestReconcileClusterClosesWhenEveryKnownReporterIsOK(t *testing.T) {
	sub := clusterSubject("cluster", "pve.quorate")
	open := openMerged(sub, rules.StateCrit)
	ok := reporter(tHostA, "pve1", "cluster", "pve.quorate", rules.StateOK)
	unknown := reporter(tHostB, "pve2", "cluster", "pve.quorate", rules.StateUnknown)
	v := ReconcileCluster(ClusterInput{ClusterID: tCluster, At: tNow, Reporters: []Reporter{ok, unknown}, Open: []Alert{open}})
	if len(v.Actions) != 1 || v.Actions[0].Kind != ActionClose || v.Actions[0].Reason != Resolved {
		t.Fatalf("actions = %+v, want a resolved close", v.Actions)
	}

	flapping := ok
	flapping.Flapping = true
	v = ReconcileCluster(ClusterInput{ClusterID: tCluster, At: tNow, Reporters: []Reporter{flapping}, Open: []Alert{open}})
	if len(v.Actions) != 1 || v.Actions[0].Kind != ActionFlapped {
		t.Fatalf("actions = %+v, want the flap latched instead of a close", v.Actions)
	}
}

func TestReconcileClusterIgnoresUnknownAndUnmeasuredReporters(t *testing.T) {
	sub := clusterSubject("qemu/100", "pve.status")
	open := openMerged(sub, rules.StateCrit)
	unknown := reporter(tHostA, "pve1", "qemu/100", "pve.status", rules.StateUnknown)
	gone := reporter(tHostB, "pve2", "qemu/100", "pve.status", rules.StateOK)
	gone.Unmeasured = true
	v := ReconcileCluster(ClusterInput{ClusterID: tCluster, At: tNow, Reporters: []Reporter{unknown, gone}, Open: []Alert{open}})
	if len(v.Actions) != 0 || len(v.Unreported) != 0 {
		t.Fatalf("verdict = %+v, want nothing: a dead node's guest keeps its alert", v)
	}
}

func TestReconcileClusterKeepsUnreportedWithinGrace(t *testing.T) {
	sub := clusterSubject("qemu/100", "pve.backup_age_seconds")
	open := openMerged(sub, rules.StateWarn)
	v := ReconcileCluster(ClusterInput{ClusterID: tCluster, At: tNow, Open: []Alert{open}})
	if len(v.Actions) != 0 || len(v.Unreported) != 1 || v.Unreported[0].AlertID != open.ID || !v.Unreported[0].Since.Equal(tNow) {
		t.Fatalf("verdict = %+v, want the alert marked unreported now", v)
	}
	since := tNow.Add(-unreportedGrace + time.Second)
	open.UnreportedSince = &since
	if v := ReconcileCluster(ClusterInput{ClusterID: tCluster, At: tNow, Open: []Alert{open}}); len(v.Actions) != 0 || len(v.Unreported) != 0 {
		t.Fatalf("verdict = %+v, want nothing within the grace", v)
	}
	// The guest arrives on its new node: the mark goes, the alert stays.
	moved := reporter(tHostB, "pve2", "qemu/100", "pve.backup_age_seconds", rules.StateWarn)
	v = ReconcileCluster(ClusterInput{ClusterID: tCluster, At: tNow, Reporters: []Reporter{moved}, Open: []Alert{open}})
	if len(v.Actions) != 0 || len(v.Unreported) != 1 || v.Unreported[0].Since != nil {
		t.Fatalf("verdict = %+v, want only the unreported mark cleared", v)
	}
}

func TestReconcileClusterClosesUnreportedAfterGrace(t *testing.T) {
	open := openMerged(clusterSubject("qemu/100", "pve.status"), rules.StateCrit)
	since := tNow.Add(-unreportedGrace)
	open.UnreportedSince = &since
	v := ReconcileCluster(ClusterInput{ClusterID: tCluster, At: tNow, Open: []Alert{open}})
	if len(v.Actions) != 1 || v.Actions[0].Kind != ActionClose || v.Actions[0].Reason != Stale {
		t.Fatalf("actions = %+v, want a stale close", v.Actions)
	}
}

func TestClusterSubjectMemberOnNodeHost(t *testing.T) {
	nodes := map[string]uuid.UUID{"pve1": tHostA, "pve2": tHostB}
	down := reporter(tHostA, "pve1", "member/pve2", "pve.online", rules.StateCrit)
	v := ReconcileCluster(ClusterInput{ClusterID: tCluster, At: tNow, NodeHosts: nodes, Reporters: []Reporter{down}})
	if len(v.Actions) != 1 {
		t.Fatalf("actions = %+v", v.Actions)
	}
	want := Subject{HostID: tHostB, ClusterID: tCluster, Scope: ScopeTuple, CheckKey: MergedCheckKey, Item: "member/pve2", Metric: "pve.online"}
	if v.Actions[0].Subject != want {
		t.Fatalf("subject = %+v, want the offline node's own host %+v", v.Actions[0].Subject, want)
	}
	// A member without a Pulsix node is the cluster's.
	stranger := reporter(tHostA, "pve1", "member/pve9", "pve.online", rules.StateCrit)
	v = ReconcileCluster(ClusterInput{ClusterID: tCluster, At: tNow, NodeHosts: nodes, Reporters: []Reporter{stranger}})
	if len(v.Actions) != 1 || v.Actions[0].Subject.HostID != uuid.Nil {
		t.Fatalf("actions = %+v, want a cluster subject", v.Actions)
	}
}

func TestReporterDetailIsCut(t *testing.T) {
	var rs []Reporter
	for i := 0; i < 100; i++ {
		r := reporter(tHostA, strings.Repeat("n", 20), "cluster", "pve.ceph_health", rules.StateWarn)
		r.Label = str("HEALTH_WARN")
		rs = append(rs, r)
	}
	if d := reporterDetail(rs); len(d) > MaxDetailBytes {
		t.Fatalf("detail is %d bytes, want at most %d", len(d), MaxDetailBytes)
	}
}
