package pb_test

import (
	"reflect"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/noixdev/pulsix/internal/pb/agentpb"
)

// TestFactsRoundTrip marshals and unmarshals an AgentMessage carrying a
// Facts body with every field set and asserts every field survives.
func TestFactsRoundTrip(t *testing.T) {
	t.Parallel()

	msg := &agentpb.AgentMessage{
		Body: &agentpb.AgentMessage_Facts{
			Facts: &agentpb.Facts{
				Values: map[string]string{
					"os":         "debian-12",
					"kernel":     "6.1.0-18-amd64",
					"agent_ver":  "v0.3a",
					"mem_total":  "16384",
					"python_ver": "3.11.2",
				},
			},
		},
	}
	b, err := proto.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal agent message: %v", err)
	}
	var got agentpb.AgentMessage
	if err := proto.Unmarshal(b, &got); err != nil {
		t.Fatalf("unmarshal agent message: %v", err)
	}
	if !proto.Equal(msg, &got) {
		t.Errorf("round-tripped agent message differs:\nwant %+v\ngot  %+v", msg, &got)
	}
	facts := got.GetFacts()
	if facts == nil {
		t.Fatal("facts oneof arm lost in round trip")
	}
	checks := map[string]bool{
		"os":         facts.Values["os"] == "debian-12",
		"kernel":     facts.Values["kernel"] == "6.1.0-18-amd64",
		"agent_ver":  facts.Values["agent_ver"] == "v0.3a",
		"mem_total":  facts.Values["mem_total"] == "16384",
		"python_ver": facts.Values["python_ver"] == "3.11.2",
	}
	for name, ok := range checks {
		if !ok {
			t.Errorf("facts value %q did not survive the round trip", name)
		}
	}
	if len(facts.Values) != 5 {
		t.Errorf("facts has %d entries, want 5", len(facts.Values))
	}
}

// TestHeartbeatRoundTrip covers the other oneof arm.
func TestHeartbeatRoundTrip(t *testing.T) {
	t.Parallel()

	msg := &agentpb.AgentMessage{
		Body: &agentpb.AgentMessage_Heartbeat{
			Heartbeat: &agentpb.Heartbeat{Version: "v0.3a"},
		},
	}
	b, err := proto.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal agent message: %v", err)
	}
	var got agentpb.AgentMessage
	if err := proto.Unmarshal(b, &got); err != nil {
		t.Fatalf("unmarshal agent message: %v", err)
	}
	if !proto.Equal(msg, &got) {
		t.Errorf("round-tripped agent message differs:\nwant %+v\ngot  %+v", msg, &got)
	}
	if hb := got.GetHeartbeat(); hb == nil || hb.Version != "v0.3a" {
		t.Errorf("heartbeat = %+v, want version v0.3a", got.GetHeartbeat())
	}
}

// TestAgentEnrollMessagesRoundTrip covers the enrollment messages.
func TestAgentEnrollMessagesRoundTrip(t *testing.T) {
	t.Parallel()

	req := &agentpb.EnrollRequest{
		Token:   "0197c0a2-0000-7000-8000-000000000001",
		CsrPem:  "-----BEGIN CERTIFICATE REQUEST-----\n...",
		Name:    "edge-1",
		Version: "v0.3a",
	}
	raw, err := proto.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var gotReq agentpb.EnrollRequest
	if err := proto.Unmarshal(raw, &gotReq); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(req, &gotReq) {
		t.Errorf("round-tripped enroll request differs:\nwant %+v\ngot  %+v", req, &gotReq)
	}

	resp := &agentpb.EnrollResponse{
		CertPem: "-----BEGIN CERTIFICATE-----\n...",
		CaPem:   "-----BEGIN CERTIFICATE-----\n...",
		HostId:  "0198f0a1-7c2d-7000-8000-000000000001",
	}
	raw, err = proto.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	var gotResp agentpb.EnrollResponse
	if err := proto.Unmarshal(raw, &gotResp); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(resp, &gotResp) {
		t.Errorf("round-tripped enroll response differs:\nwant %+v\ngot  %+v", resp, &gotResp)
	}

	renew := &agentpb.RenewRequest{CsrPem: "-----BEGIN CERTIFICATE REQUEST-----\n..."}
	raw, err = proto.Marshal(renew)
	if err != nil {
		t.Fatal(err)
	}
	var gotRenew agentpb.RenewRequest
	if err := proto.Unmarshal(raw, &gotRenew); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(renew, &gotRenew) {
		t.Errorf("round-tripped renew request differs:\nwant %+v\ngot  %+v", renew, &gotRenew)
	}

	manager := &agentpb.ManagerMessage{Ack: true}
	raw, err = proto.Marshal(manager)
	if err != nil {
		t.Fatal(err)
	}
	var gotManager agentpb.ManagerMessage
	if err := proto.Unmarshal(raw, &gotManager); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(manager, &gotManager) {
		t.Errorf("round-tripped manager message differs:\nwant %+v\ngot  %+v", manager, &gotManager)
	}
}

// TestCheckResultsRoundTrip covers the CheckResults oneof arm in AgentMessage.
func TestCheckResultsRoundTrip(t *testing.T) {
	t.Parallel()

	ts := &timestamppb.Timestamp{Seconds: 1695206400, Nanos: 123456789}
	msg := &agentpb.AgentMessage{
		Body: &agentpb.AgentMessage_CheckResults{
			CheckResults: &agentpb.CheckResults{
				Results: []*agentpb.CheckResult{
					{
						CheckKey: "disk.usage",
						Item:     "/",
						Metric:   "percent",
						At:       ts,
						Observation: &agentpb.CheckResult_Value{
							Value: 75.5,
						},
					},
					{
						CheckKey: "http.status",
						Item:     "",
						Metric:   "status_code",
						At:       ts,
						Observation: &agentpb.CheckResult_Label{
							Label: "ok",
						},
					},
					{
						CheckKey: "memory.check",
						Item:     "",
						Metric:   "available_mb",
						At:       ts,
						Observation: &agentpb.CheckResult_Error{
							Error: "failed to collect",
						},
					},
				},
			},
		},
	}
	b, err := proto.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal agent message: %v", err)
	}
	var got agentpb.AgentMessage
	if err := proto.Unmarshal(b, &got); err != nil {
		t.Fatalf("unmarshal agent message: %v", err)
	}
	if !proto.Equal(msg, &got) {
		t.Errorf("round-tripped agent message differs:\nwant %+v\ngot  %+v", msg, &got)
	}
	results := got.GetCheckResults()
	if results == nil {
		t.Fatal("check results oneof arm lost in round trip")
	}
	if len(results.Results) != 3 {
		t.Fatalf("got %d results, want 3", len(results.Results))
	}
	// Verify first result (value observation)
	if results.Results[0].CheckKey != "disk.usage" || results.Results[0].GetValue() != 75.5 {
		t.Errorf("first result: got %+v", results.Results[0])
	}
	// Verify second result (label observation)
	if results.Results[1].CheckKey != "http.status" || results.Results[1].GetLabel() != "ok" {
		t.Errorf("second result: got %+v", results.Results[1])
	}
	// Verify third result (error observation)
	if results.Results[2].CheckKey != "memory.check" || results.Results[2].GetError() != "failed to collect" {
		t.Errorf("third result: got %+v", results.Results[2])
	}
}

// TestCheckConfigRoundTrip covers the check configuration message.
func TestCheckConfigRoundTrip(t *testing.T) {
	t.Parallel()

	config := &agentpb.CheckConfig{
		Version: "v1.2.3",
		Checks: []*agentpb.CheckSpec{
			{
				Key:             "disk.usage",
				Plugin:          "disk_check",
				ParamsJson:      `{"paths":["/","/home"]}`,
				IntervalSeconds: 300,
			},
			{
				Key:             "http.endpoint",
				Plugin:          "http_check",
				ParamsJson:      `{"url":"https://example.com/health"}`,
				IntervalSeconds: 60,
			},
		},
	}
	manager := &agentpb.ManagerMessage{
		CheckConfig: config,
	}
	b, err := proto.Marshal(manager)
	if err != nil {
		t.Fatalf("marshal manager message: %v", err)
	}
	var got agentpb.ManagerMessage
	if err := proto.Unmarshal(b, &got); err != nil {
		t.Fatalf("unmarshal manager message: %v", err)
	}
	if !proto.Equal(manager, &got) {
		t.Errorf("round-tripped manager message differs:\nwant %+v\ngot  %+v", manager, &got)
	}
	gotConfig := got.CheckConfig
	if gotConfig == nil {
		t.Fatal("check config lost in round trip")
	}
	if gotConfig.Version != "v1.2.3" {
		t.Errorf("config version: got %q, want v1.2.3", gotConfig.Version)
	}
	if len(gotConfig.Checks) != 2 {
		t.Fatalf("got %d checks, want 2", len(gotConfig.Checks))
	}
	if gotConfig.Checks[0].Key != "disk.usage" || gotConfig.Checks[0].Plugin != "disk_check" {
		t.Errorf("first check: got %+v", gotConfig.Checks[0])
	}
}

// TestManagerMessageAckAndConfig covers that ack and check_config are both accessible.
func TestManagerMessageAckAndConfig(t *testing.T) {
	t.Parallel()

	// Test ack field still works as before
	ackMsg := &agentpb.ManagerMessage{Ack: true}
	b, err := proto.Marshal(ackMsg)
	if err != nil {
		t.Fatalf("marshal ack message: %v", err)
	}
	var gotAck agentpb.ManagerMessage
	if err := proto.Unmarshal(b, &gotAck); err != nil {
		t.Fatalf("unmarshal ack message: %v", err)
	}
	if !gotAck.Ack {
		t.Error("ack field lost in round trip")
	}

	// Test check_config field
	config := &agentpb.CheckConfig{
		Version: "test-v1",
		Checks: []*agentpb.CheckSpec{
			{
				Key:    "test.check",
				Plugin: "test_plugin",
			},
		},
	}
	configMsg := &agentpb.ManagerMessage{CheckConfig: config}
	b, err = proto.Marshal(configMsg)
	if err != nil {
		t.Fatalf("marshal config message: %v", err)
	}
	var gotConfig agentpb.ManagerMessage
	if err := proto.Unmarshal(b, &gotConfig); err != nil {
		t.Fatalf("unmarshal config message: %v", err)
	}
	if gotConfig.CheckConfig == nil {
		t.Fatal("check config field lost in round trip")
	}
	if gotConfig.CheckConfig.Version != "test-v1" {
		t.Errorf("config version: got %q, want test-v1", gotConfig.CheckConfig.Version)
	}
}

// TestHeartbeatWithConfigVersion covers the updated Heartbeat with config_version.
func TestHeartbeatWithConfigVersion(t *testing.T) {
	t.Parallel()

	msg := &agentpb.AgentMessage{
		Body: &agentpb.AgentMessage_Heartbeat{
			Heartbeat: &agentpb.Heartbeat{
				Version:       "v0.3b",
				ConfigVersion: "cfg-v1.2.3",
			},
		},
	}
	b, err := proto.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal agent message: %v", err)
	}
	var got agentpb.AgentMessage
	if err := proto.Unmarshal(b, &got); err != nil {
		t.Fatalf("unmarshal agent message: %v", err)
	}
	if !proto.Equal(msg, &got) {
		t.Errorf("round-tripped agent message differs:\nwant %+v\ngot  %+v", msg, &got)
	}
	hb := got.GetHeartbeat()
	if hb == nil {
		t.Fatal("heartbeat lost in round trip")
	}
	if hb.Version != "v0.3b" || hb.ConfigVersion != "cfg-v1.2.3" {
		t.Errorf("heartbeat: got %+v", hb)
	}
}

func TestRegisterAgentServiceServer(t *testing.T) {
	t.Parallel()

	// The generated server interface exposes exactly the three contract
	// RPCs: Enroll, Renew, AgentStream.
	if got := reflect.TypeOf((*agentpb.AgentServiceServer)(nil)).Elem().NumMethod(); got != 3 {
		t.Errorf("AgentServiceServer has %d methods, want 3", got)
	}
	for _, name := range []string{"Enroll", "Renew", "AgentStream"} {
		_, ok := reflect.TypeOf((*agentpb.AgentServiceServer)(nil)).Elem().MethodByName(name)
		if !ok {
			t.Errorf("AgentServiceServer is missing method %q", name)
		}
	}
	// grpc.NewServer accepts the generated Unimplemented server...
	unimplemented := grpc.NewServer()
	agentpb.RegisterAgentServiceServer(unimplemented, agentpb.UnimplementedAgentServiceServer{})
	unimplemented.Stop()
}

// TestProbeFieldNumbers pins the wire numbers of the probe vantage fields
// (backlog 3.13a). They are the contract with every agent build; a manager
// and an agent of different releases must agree on them.
func TestProbeFieldNumbers(t *testing.T) {
	t.Parallel()
	cases := []struct {
		msg   proto.Message
		field string
		num   int32
	}{
		{&agentpb.Heartbeat{}, "probes_supported", 7},
		{&agentpb.Heartbeat{}, "probe_config_version", 8},
		{&agentpb.ManagerMessage{}, "probe_config", 3},
		{&agentpb.AgentMessage{}, "probe_results", 4},
		{&agentpb.ProbeConfig{}, "version", 1},
		{&agentpb.ProbeConfig{}, "probes", 2},
		{&agentpb.ProbeSpec{}, "target_host_id", 1},
		{&agentpb.ProbeSpec{}, "check_key", 2},
		{&agentpb.ProbeSpec{}, "plugin", 3},
		{&agentpb.ProbeSpec{}, "params_json", 4},
		{&agentpb.ProbeSpec{}, "interval_seconds", 5},
		{&agentpb.ProbeSpec{}, "address", 6},
		{&agentpb.ProbeResults{}, "results", 1},
		{&agentpb.ProbeResult{}, "target_host_id", 1},
		{&agentpb.ProbeResult{}, "check_key", 2},
		{&agentpb.ProbeResult{}, "item", 3},
		{&agentpb.ProbeResult{}, "metric", 4},
		{&agentpb.ProbeResult{}, "at", 5},
		{&agentpb.ProbeResult{}, "value", 6},
		{&agentpb.ProbeResult{}, "label", 7},
		{&agentpb.ProbeResult{}, "error", 8},
	}
	for _, tc := range cases {
		desc := tc.msg.ProtoReflect().Descriptor()
		f := desc.Fields().ByName(protoreflect.Name(tc.field))
		if f == nil {
			t.Errorf("%s.%s missing", desc.Name(), tc.field)
			continue
		}
		if int32(f.Number()) != tc.num {
			t.Errorf("%s.%s = %d, want %d", desc.Name(), tc.field, f.Number(), tc.num)
		}
	}
}

// TestProbeMessagesRoundTrip marshals a ProbeConfig on a ManagerMessage and
// ProbeResults on an AgentMessage with every field set.
func TestProbeMessagesRoundTrip(t *testing.T) {
	t.Parallel()
	msgs := []proto.Message{
		&agentpb.ManagerMessage{Ack: true, ProbeConfig: &agentpb.ProbeConfig{Version: "v", Probes: []*agentpb.ProbeSpec{{
			TargetHostId: "0198f0a1-7c2d-7000-8000-000000000001", CheckKey: "web", Plugin: "http",
			ParamsJson: `{"url":"https://x"}`, IntervalSeconds: 60, Address: "10.0.0.1",
		}}}},
		&agentpb.AgentMessage{Body: &agentpb.AgentMessage_ProbeResults{ProbeResults: &agentpb.ProbeResults{Results: []*agentpb.ProbeResult{
			{TargetHostId: "t", CheckKey: "web", Item: "i", Metric: "http.up", At: timestamppb.Now(), Observation: &agentpb.ProbeResult_Value{Value: 1}},
			{TargetHostId: "t", CheckKey: "web", Metric: "http.json.text", Observation: &agentpb.ProbeResult_Label{Label: "ok"}},
			{TargetHostId: "t", CheckKey: "web", Metric: "http.up", Observation: &agentpb.ProbeResult_Error{Error: "refused"}},
		}}}},
		&agentpb.AgentMessage{Body: &agentpb.AgentMessage_Heartbeat{Heartbeat: &agentpb.Heartbeat{ProbesSupported: true, ProbeConfigVersion: "v"}}},
	}
	for _, m := range msgs {
		b, err := proto.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		got := m.ProtoReflect().New().Interface()
		if err := proto.Unmarshal(b, got); err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(m, got) {
			t.Errorf("round trip differs:\nwant %v\ngot  %v", m, got)
		}
	}
}

// TestStatusPageFieldNumbers pins the wire numbers of the status page
// fields (backlog 3.132), and that an older peer's message — one without
// them — still decodes with them unset.
func TestStatusPageFieldNumbers(t *testing.T) {
	t.Parallel()
	cases := []struct {
		msg   proto.Message
		field string
		num   int32
	}{
		{&agentpb.Heartbeat{}, "status_page", 9},
		{&agentpb.ManagerMessage{}, "agent_names", 4},
		{&agentpb.AgentNames{}, "org_name", 1},
		{&agentpb.AgentNames{}, "host_name", 2},
	}
	for _, tc := range cases {
		desc := tc.msg.ProtoReflect().Descriptor()
		f := desc.Fields().ByName(protoreflect.Name(tc.field))
		if f == nil {
			t.Errorf("%s.%s missing", desc.Name(), tc.field)
			continue
		}
		if int32(f.Number()) != tc.num {
			t.Errorf("%s.%s = %d, want %d", desc.Name(), tc.field, f.Number(), tc.num)
		}
	}
	modes := map[agentpb.StatusPageMode]int32{
		agentpb.StatusPageMode_STATUS_PAGE_MODE_UNSPECIFIED: 0, agentpb.StatusPageMode_STATUS_PAGE_MODE_OFF: 1,
		agentpb.StatusPageMode_STATUS_PAGE_MODE_LOOPBACK: 2, agentpb.StatusPageMode_STATUS_PAGE_MODE_NETWORK: 3,
		agentpb.StatusPageMode_STATUS_PAGE_MODE_FAILED: 4,
	}
	for m, n := range modes {
		if int32(m) != n {
			t.Errorf("%v = %d, want %d", m, m, n)
		}
	}

	b, err := proto.Marshal(&agentpb.ManagerMessage{Ack: true})
	if err != nil {
		t.Fatal(err)
	}
	var got agentpb.ManagerMessage
	if err := proto.Unmarshal(b, &got); err != nil || got.GetAgentNames() != nil {
		t.Fatalf("an older manager's ack: %v, names %v", err, got.GetAgentNames())
	}
	msg := &agentpb.ManagerMessage{Ack: true, AgentNames: &agentpb.AgentNames{OrgName: "Acme", HostName: "web-1"}}
	if b, err = proto.Marshal(msg); err != nil {
		t.Fatal(err)
	}
	if err := proto.Unmarshal(b, &got); err != nil || !proto.Equal(msg, &got) {
		t.Fatalf("round trip: %v %v", err, &got)
	}
}

// TestResultDropsFieldNumbers pins the wire numbers of the heartbeat's
// result drops (backlog 3.27), and that an older agent's heartbeat — one
// without them — decodes with no report at all, which is not a report of
// zero.
func TestResultDropsFieldNumbers(t *testing.T) {
	t.Parallel()
	cases := []struct {
		msg   proto.Message
		field string
		num   int32
	}{
		{&agentpb.Heartbeat{}, "result_drops", 10},
		{&agentpb.ResultDrops{}, "since", 1},
		{&agentpb.ResultDrops{}, "check_results", 2},
		{&agentpb.ResultDrops{}, "probe_results", 3},
		{&agentpb.ResultDrops{}, "last_check_loss", 4},
		{&agentpb.ResultLoss{}, "count", 1},
		{&agentpb.ResultLoss{}, "oldest", 2},
		{&agentpb.ResultLoss{}, "newest", 3},
	}
	for _, tc := range cases {
		desc := tc.msg.ProtoReflect().Descriptor()
		f := desc.Fields().ByName(protoreflect.Name(tc.field))
		if f == nil {
			t.Errorf("%s.%s missing", desc.Name(), tc.field)
			continue
		}
		if int32(f.Number()) != tc.num {
			t.Errorf("%s.%s = %d, want %d", desc.Name(), tc.field, f.Number(), tc.num)
		}
	}

	b, err := proto.Marshal(&agentpb.Heartbeat{Version: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	var got agentpb.Heartbeat
	if err := proto.Unmarshal(b, &got); err != nil || got.GetResultDrops() != nil {
		t.Fatalf("an older agent's heartbeat: %v, drops %v", err, got.GetResultDrops())
	}
	since := timestamppb.Now()
	msg := &agentpb.Heartbeat{Version: "v1", ResultDrops: &agentpb.ResultDrops{
		Since: since, CheckResults: 0, ProbeResults: 0,
	}}
	if b, err = proto.Marshal(msg); err != nil {
		t.Fatal(err)
	}
	if err := proto.Unmarshal(b, &got); err != nil || got.GetResultDrops() == nil || !proto.Equal(msg, &got) {
		t.Fatalf("a report of zero drops must survive the round trip as a report: %v %v", err, &got)
	}
}
