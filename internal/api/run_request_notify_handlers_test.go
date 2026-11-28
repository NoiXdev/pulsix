package api_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/notify"
	"github.com/noixdev/pulsix/internal/oncall"
	"github.com/noixdev/pulsix/internal/requestnotify"
)

type runRequestNotifyOut struct {
	Notifications struct {
		Channels []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Enabled bool   `json:"enabled"`
		} `json:"channels"`
		Rotation *struct {
			ID string `json:"id"`
		} `json:"rotation"`
		Window *struct {
			Cron            string `json:"cron"`
			DurationSeconds int64  `json:"duration_seconds"`
			Timezone        string `json:"timezone"`
		} `json:"window"`
	} `json:"notifications"`
}

// createWebhookChannel creates a raw webhook channel as admin and returns
// its id.
func createWebhookChannel(t *testing.T, f runFixture, name string) string {
	t.Helper()
	resp := postJSON(t, f.adminC, f.channelsURL(), map[string]any{"kind": "webhook", "name": name, "webhook": map[string]any{"url": "https://hooks.example.test/" + name}})
	var ch struct {
		Channel channelOut `json:"channel"`
	}
	decodeInto(t, resp, &ch)
	return ch.Channel.ID
}

func TestRunRequestNotificationsRoutes(t *testing.T) {
	f := newRunFixture(t, "rrn-routes")
	url := f.s.HTTP.URL + "/api/v1/orgs/" + f.orgSlug + "/run-request-notifications"
	var got runRequestNotifyOut
	decodeInto(t, requestJSON(t, f.operatorC, http.MethodGet, url, nil), &got)
	if len(got.Notifications.Channels) != 0 || got.Notifications.Rotation != nil || got.Notifications.Window != nil {
		t.Fatalf("default = %+v", got.Notifications)
	}
	ch := createWebhookChannel(t, f, "approvers")
	body := map[string]any{
		"channels": []string{ch},
		"window":   map[string]any{"cron": "0 7 * * 1-5", "duration_seconds": 39600, "timezone": "Europe/Berlin"},
	}
	if resp := requestJSON(t, f.operatorC, http.MethodPut, url, body); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("operator put = %d, want 403 (channels.write)", resp.StatusCode)
	}
	decodeInto(t, requestJSON(t, f.adminC, http.MethodPut, url, body), &got)
	if len(got.Notifications.Channels) != 1 || got.Notifications.Channels[0].Name != "approvers" || !got.Notifications.Channels[0].Enabled ||
		got.Notifications.Window == nil || got.Notifications.Window.DurationSeconds != 39600 {
		t.Fatalf("stored = %+v", got.Notifications)
	}
	assertAuditEvent(t, f.s, f.adminC, f.orgSlug, "PUT updateRunRequestNotifications", "channel", "")

	for name, bad := range map[string]map[string]any{
		"unknown channel":  {"channels": []string{"0195f6f0-0000-7000-8000-000000000001"}},
		"unknown rotation": {"channels": []string{}, "rotation_id": "0195f6f0-0000-7000-8000-000000000002"},
		"not an id":        {"channels": []string{"nope"}},
		"window too long":  {"channels": []string{ch}, "window": map[string]any{"cron": "0 7 * * *", "duration_seconds": 90000, "timezone": "UTC"}},
	} {
		resp := requestJSON(t, f.adminC, http.MethodPut, url, bad)
		if resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%s = %d %s, want 400", name, resp.StatusCode, mustReadBody(t, resp))
		}
	}
	// Turned off by an empty setting.
	got = runRequestNotifyOut{}
	decodeInto(t, requestJSON(t, f.adminC, http.MethodPut, url, map[string]any{"channels": []string{}}), &got)
	if len(got.Notifications.Channels) != 0 || got.Notifications.Window != nil {
		t.Fatalf("cleared = %+v", got.Notifications)
	}
}

// TestRunRequestIsAnnouncedAndFollowedUp drives the whole path: a run
// request an assistant makes is announced on the chosen channel with its
// link and without its reason, and its approval through the REST route is
// followed up there at once.
func TestRunRequestIsAnnouncedAndFollowedUp(t *testing.T) {
	f := newRunRequestFixture(t, "rrn-flow")
	ch := createWebhookChannel(t, f.runFixture, "approvers")
	url := f.s.HTTP.URL + f.orgPath() + "/run-request-notifications"
	if resp := requestJSON(t, f.adminC, http.MethodPut, url, map[string]any{"channels": []string{ch}}); resp.StatusCode != http.StatusOK {
		t.Fatalf("put = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	notifier := requestnotify.NewNotifier(requestnotify.NewSQLStore(f.s.DB), f.s.Deps.RunRequests,
		notify.NewOutbox(f.s.DB, "https://pulsix.example.test", time.Now, rand.Reader, nil), oncall.NewSQLStore(f.s.DB), "https://pulsix.example.test", time.Now, nil)
	f.s.Deps.RunRequests.SetNotifier(notifier)

	created := f.request(t, map[string]any{"reason": "SECRET-REASON deploy the web tier"})
	if err := notifier.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	type row struct {
		key, kind string
		payload   []byte
	}
	read := func() []row {
		rows, err := f.s.DB.Pool().Query(context.Background(), `SELECT event_key, event_kind, payload FROM notification_deliveries WHERE org_id = $1 ORDER BY created_at, event_key`, f.orgID)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.key, &r.kind, &r.payload); err != nil {
				t.Fatal(err)
			}
			out = append(out, r)
		}
		return out
	}
	got := read()
	if len(got) != 1 || got[0].kind != "run_request.waiting" || got[0].key != "run-request:"+created.Request.ID+":waiting" {
		t.Fatalf("deliveries = %+v", got)
	}
	var ev notify.Event
	if err := json.Unmarshal(got[0].payload, &ev); err != nil {
		t.Fatal(err)
	}
	if ev.URL != "https://pulsix.example.test"+created.ApprovalPath || ev.Request.RequestedBy != "assistant" || !ev.Request.ViaToken ||
		ev.Request.Hosts == nil || *ev.Request.Hosts != 1 || ev.Template == nil || ev.Template.Name != "deploy" {
		t.Fatalf("announcement = %+v %+v", ev, ev.Request)
	}
	if strings.Contains(string(got[0].payload), "SECRET-REASON") {
		t.Fatalf("the announcement carries the reason: %s", got[0].payload)
	}

	// The dispatcher sent it; the approval is followed up right away.
	if _, err := f.s.DB.Pool().Exec(context.Background(), `UPDATE notification_deliveries SET status = 'sent', attempts = 1, sent_at = now() WHERE org_id = $1`, f.orgID); err != nil {
		t.Fatal(err)
	}
	d := f.detail(t, created.Request.ID)
	if resp := f.approve(t, f.adminC, created.Request.ID, d.Fingerprint); resp.StatusCode != http.StatusOK {
		t.Fatalf("approve = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	got = read()
	if len(got) != 2 || got[1].kind != "run_request.closed" {
		t.Fatalf("deliveries after the approval = %+v", got)
	}
	if err := json.Unmarshal(got[1].payload, &ev); err != nil {
		t.Fatal(err)
	}
	if ev.Request.Status != "approved" || ev.Request.DecidedBy == "" {
		t.Fatalf("follow-up = %+v", ev.Request)
	}
}
