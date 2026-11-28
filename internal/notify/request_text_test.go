package notify_test

import (
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/notify"
	"github.com/noixdev/pulsix/internal/notify/notifytest"
)

// lineTexts joins a message's lines as "label: text" for assertions.
func lineTexts(m notify.Message) string {
	var b strings.Builder
	for _, l := range m.Lines {
		b.WriteString(l.Label + ": " + l.Text + "\n")
	}
	return b.String()
}

func TestComposeRunRequest(t *testing.T) {
	waiting := notifytest.RequestWaiting()
	m := notify.Compose(waiting)
	if m.Title != "Run request waits for approval: patch-all" {
		t.Errorf("title %q", m.Title)
	}
	if m.Level != notify.LevelWarn {
		t.Errorf("level %q, want warn", m.Level)
	}
	lines := lineTexts(m)
	for _, want := range []string{"Template: patch-all", "Requested by: claude-laptop (assistant token)", "Hosts: 3", "Expires: 2026-11-27T09:30:00Z"} {
		if !strings.Contains(lines, want) {
			t.Errorf("lines lack %q:\n%s", want, lines)
		}
	}
	if m.URL != waiting.URL {
		t.Errorf("url %q", m.URL)
	}

	cases := []struct {
		status, decidedBy, title string
		level                    notify.Level
	}{
		{"approved", "Alice Admin", "Run request approved by Alice Admin: patch-all", notify.LevelOK},
		{"rejected", "Alice Admin", "Run request rejected by Alice Admin: patch-all", notify.LevelInfo},
		{"expired", "", "Run request expired without a decision: patch-all", notify.LevelInfo},
	}
	for _, c := range cases {
		ev := notifytest.RequestApproved()
		ev.Request.Status, ev.Request.DecidedBy = c.status, c.decidedBy
		got := notify.Compose(ev)
		if got.Title != c.title || got.Level != c.level {
			t.Errorf("%s: title %q level %q, want %q %q", c.status, got.Title, got.Level, c.title, c.level)
		}
		if strings.Contains(lineTexts(got), "Expires") {
			t.Errorf("%s: a follow-up names no expiry:\n%s", c.status, lineTexts(got))
		}
	}
}

func TestComposeRunRequestKindsAndPeople(t *testing.T) {
	cases := []struct{ kind, want string }{
		{"retry_failed", "Retry request waits for approval: patch-all"},
		{"schedule", "Schedule request waits for approval: patch-all"},
		{"trigger", "Webhook trigger request waits for approval: patch-all"},
		{"schedule_review", "Schedule review waits for approval: patch-all"},
		{"trigger_review", "Trigger review waits for approval: patch-all"},
		{"something_new", "Request waits for approval: patch-all"},
	}
	for _, c := range cases {
		ev := notifytest.RequestWaiting()
		ev.Request.Kind = c.kind
		if got := notify.Compose(ev).Title; got != c.want {
			t.Errorf("%s: title %q, want %q", c.kind, got, c.want)
		}
	}
	// A repository sync trigger has no template, a person asked without a
	// token, and the hosts are unknown: no such lines, no dangling colon.
	ev := notifytest.RequestWaiting()
	ev.Template, ev.Request.ViaToken, ev.Request.RequestedBy, ev.Request.Hosts = nil, false, "Bob", nil
	ev.Request.Kind = "trigger"
	m := notify.Compose(ev)
	if m.Title != "Webhook trigger request waits for approval" {
		t.Errorf("title %q", m.Title)
	}
	lines := lineTexts(m)
	if !strings.Contains(lines, "Requested by: Bob\n") || strings.Contains(lines, "Hosts") || strings.Contains(lines, "Template") {
		t.Errorf("lines:\n%s", lines)
	}
}

func TestRenderEmailRunRequest(t *testing.T) {
	subject, body := notify.RenderEmailForTest(notifytest.RequestWaiting())
	if subject != "[Pulsix] Run request waits for approval: patch-all" {
		t.Errorf("subject %q", subject)
	}
	for _, want := range []string{"Template:  patch-all", "Requested: claude-laptop (assistant token)", "Hosts:     3", "Expires:", notifytest.Base + "/runs/requests/"} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q:\n%s", want, body)
		}
	}
	subject, body = notify.RenderEmailForTest(notifytest.RequestApproved())
	if subject != "[Pulsix] Run request approved by Alice Admin: patch-all" {
		t.Errorf("subject %q", subject)
	}
	if strings.Contains(body, "Expires") || strings.Contains(body, "test message") {
		t.Errorf("follow-up body:\n%s", body)
	}
}

func TestRunRequestPlaceholders(t *testing.T) {
	tmpl := `{"kind": "{{event.kind}}", "status": "{{request.status}}", "by": {{request.requested_by | json}}, "hosts": {{request.hosts | json}}, "decided": "{{request.decided_by}}", "url": "{{event.url}}", "kind2": "{{request.kind}}", "id": "{{request.id}}", "token": {{request.via_token | json}}, "expires": "{{request.expires_at}}"}`
	body, err := notify.RenderWebhookBodyForTest(tmpl, notifytest.RequestApproved())
	if err != nil {
		t.Fatal(err)
	}
	want := `{"kind": "run_request.closed", "status": "approved", "by": "claude-laptop", "hosts": 3, "decided": "Alice Admin", "url": "` + notifytest.Base + `/runs/requests/` + notifytest.ID(30).String() + `", "kind2": "run", "id": "` + notifytest.ID(30).String() + `", "token": true, "expires": "2026-11-27T09:30:00Z"}`
	if string(body) != want {
		t.Errorf("body\n%s\nwant\n%s", body, want)
	}
	// The save-time JSON check renders every kind's sample, the two new
	// ones included, so a JSON template over request fields is accepted.
	if err := notify.CheckBodyTemplateForTest(tmpl, true); err != nil {
		t.Errorf("check: %v", err)
	}
}
