package personalnotify

import (
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/notifyprefs"
	"github.com/noixdev/pulsix/internal/webpush"
)

func TestRenderPushPayload(t *testing.T) {
	for _, tc := range []struct {
		name, lang string
		m          mailContent
		want       webpush.Notification
	}{
		{"critical", "en", mailContent{Event: notifyprefs.EventAlertCritical, Count: 1, Subject: Subject{Host: "web-1", Check: "cpu", Severity: "crit"}, Link: "alerts?host=h"},
			webpush.Notification{Title: "Acme", Body: "Critical: cpu on web-1", URL: "https://p.example/o/acme/alerts?host=h"}},
		{"summary in German", "de", mailContent{Event: notifyprefs.EventAlertCritical, Summary: true, Count: 37, Link: "alerts?host=h"},
			webpush.Notification{Title: "Acme", Body: "37 kritische Alarme", URL: "https://p.example/o/acme/alerts"}},
		{"a request", "en", mailContent{Event: notifyprefs.EventRunRequestWaiting, Count: 1, Subject: Subject{RequestKind: "run", Template: "deploy"}, Link: "runs/requests/1"},
			webpush.Notification{Title: "Acme", Body: "Run request waits for approval: deploy", URL: "https://p.example/o/acme/runs/requests/1"}},
		{"a link that leaves the organization", "en", mailContent{Event: notifyprefs.EventRunFailed, Count: 1, Link: "https://evil.example/"},
			webpush.Notification{Title: "Acme", Body: "A run failed", URL: "https://p.example/o/acme/hosts"}},
		{"control characters", "en", mailContent{Event: notifyprefs.EventAlertWarning, Count: 1, Subject: Subject{Host: "web\n1", Check: "disk"}},
			webpush.Notification{Title: "Acme", Body: "Warning: disk on web 1", URL: "https://p.example/o/acme/hosts"}},
	} {
		got := renderPush(tc.lang, tc.m, "Acme", "acme", "https://p.example/")
		if got != tc.want {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
	long := renderPush("en", mailContent{Event: notifyprefs.EventAlertWarning, Count: 1, Subject: Subject{Host: strings.Repeat("h", 400)}}, strings.Repeat("o", 300), "acme", "")
	if n := len([]rune(long.Title)); n != maxPushTitle {
		t.Errorf("title of %d runes", n)
	}
	if n := len([]rune(long.Body)); n != maxPushBody || !strings.HasSuffix(long.Body, "…") {
		t.Errorf("body of %d runes: %q", n, long.Body)
	}
}
