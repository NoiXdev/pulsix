package mcp_test

import (
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/api/apitest"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/jobs"
)

// TestToolsSurviveADatabaseFailureAtEveryStep calls a reading and a
// writing tool of each kind that chains several requests, failing each
// statement the call runs in turn (testdb.QueryFailer.Sweep), each run on
// a session of its own: whatever fails, the tool answers, and no answer
// shows the database's error. The list is short on purpose: every step
// opens a session, and the tools share the transport and error paths.
func TestToolsSurviveADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	f := orgFixtureOn(t, apitest.NewFailing(t, failer))
	job := f.startJob(t, []jobs.Event{{Seq: 1, Host: "web-1", Task: "t", State: "ok", Payload: payload("hello")}})
	tools := []struct {
		name string
		args map[string]any
	}{
		{"get_host", map[string]any{"host_id": f.host.String()}},
		{"list_hosts", map[string]any{}},
		{"get_group", map[string]any{"group_id": f.group.String()}},
		{"get_job_template", map[string]any{"template_id": f.template.String()}},
		{"get_job", map[string]any{"job_id": job.String()}},
		{"set_group_vars", map[string]any{"group_id": f.group.String(), "vars": map[string]any{}}},
	}
	steps := 0
	for _, tool := range tools {
		var text string
		n := failer.Sweep(t, func() func() error {
			// A session whose request failed may be gone; each run
			// opens its own, before the failure is armed.
			session, err := connect(t, f.s, f.token)
			if err != nil {
				t.Fatalf("connect: %v", err)
			}
			return func() error {
				text, _ = call(t, session, tool.name, tool.args)
				_ = session.Close()
				return nil
			}
		}, func(step int, _ error) {
			for _, leak := range []string{"context canceled", "SQLSTATE", "-- name:"} {
				if strings.Contains(text, leak) {
					t.Errorf("%s, step %d failed (%.60s): the answer shows the database error: %s", tool.name, step, failer.FailedSQL(), text)
				}
			}
		})
		if n == 0 {
			t.Errorf("%s ran no statement", tool.name)
		}
		steps += n
	}
	if steps < len(tools) {
		t.Fatalf("swept %d steps; the sweep broke", steps)
	}
}
