package notify_test

import (
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/notify"
	"github.com/noixdev/pulsix/internal/notify/notifytest"
)

func TestComposeDevices(t *testing.T) {
	m := notify.Compose(notifytest.DevicesWaiting())
	if m.Title != "3 devices wait for approval in Acme" || m.Level != notify.LevelWarn {
		t.Fatalf("waiting = %q %v", m.Title, m.Level)
	}
	one := notifytest.DevicesWaiting()
	one.Devices = &notify.DevicesSummary{Waiting: 1, New: 1}
	if m := notify.Compose(one); m.Title != "1 device waits for approval in Acme" {
		t.Fatalf("one = %q", m.Title)
	}
	m = notify.Compose(notifytest.DevicesCleared())
	if !strings.HasPrefix(m.Title, "No devices wait for approval") || m.Level != notify.LevelOK {
		t.Fatalf("cleared = %q %v", m.Title, m.Level)
	}
}

func TestRenderEmailDevices(t *testing.T) {
	subject, body := notify.RenderEmailForTest(notifytest.DevicesWaiting())
	if subject != "[Pulsix] 3 devices wait for approval in Acme" || !strings.Contains(body, "Waiting") ||
		!strings.Contains(body, "New") || !strings.Contains(body, "/agents?tab=waiting") {
		t.Fatalf("e-mail %q:\n%s", subject, body)
	}
	subject, body = notify.RenderEmailForTest(notifytest.DevicesCleared())
	if !strings.Contains(subject, "No devices wait") || strings.Contains(body, "Waiting") {
		t.Fatalf("cleared e-mail %q:\n%s", subject, body)
	}
}

func TestDevicePlaceholders(t *testing.T) {
	out, err := notify.RenderWebhookBodyForTest(`{"w":{{devices.waiting}},"n":{{devices.new}}}`, notifytest.DevicesWaiting())
	if err != nil || string(out) != `{"w":3,"n":2}` {
		t.Fatalf("body = %s, %v", out, err)
	}
}
