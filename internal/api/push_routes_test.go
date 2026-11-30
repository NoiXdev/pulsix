package api_test

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/api/apitest"
	"github.com/noixdev/pulsix/internal/webpush"
)

const pushPath = "/api/v1/auth/me/push"

type pushDoc struct {
	Enabled     bool   `json:"enabled"`
	PublicKey   string `json:"public_key"`
	Unreachable bool   `json:"unreachable"`
	Browsers    []struct {
		ID          string `json:"id"`
		Browser     string `json:"browser"`
		System      string `json:"system"`
		ThisSession bool   `json:"this_session"`
	} `json:"browsers"`
}

func pushCall(t *testing.T, c *http.Client, method, url string, body any) (int, pushDoc) {
	t.Helper()
	resp := requestJSON(t, c, method, url, body)
	raw := mustReadBody(t, resp)
	var d pushDoc
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal([]byte(raw), &d); err != nil {
			t.Fatalf("%v: %s", err, raw)
		}
	}
	return resp.StatusCode, d
}

// newBrowserSubscription is what a browser's PushSubscription.toJSON gives.
func newBrowserSubscription(t *testing.T, endpoint string) map[string]any {
	t.Helper()
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]any{"endpoint": endpoint, "p256dh": base64.RawURLEncoding.EncodeToString(k.PublicKey().Bytes()),
		"auth": base64.RawURLEncoding.EncodeToString([]byte("0123456789abcdef"))}
}

func pushBrowserCount(t *testing.T, s *apitest.Server, user uuid.UUID) int {
	t.Helper()
	var n int
	if err := s.DB.Pool().QueryRow(t.Context(), `SELECT count(*) FROM push_subscriptions WHERE user_id = $1`, user).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestPushRoutes (backlog 4.44c): the person turns push on in a browser,
// sees it as this session's, sends a test that reaches it, sees when the
// push services could not be reached, and removes it; the push column is
// in the settings; bad subscriptions are refused.
func TestPushRoutes(t *testing.T) {
	s := apitest.New(t)
	alice := s.SeedUser("push-routes@example.test", "correct horse battery")
	s.SeedOrg("push-routes", alice)
	c := s.LoginAs(alice)

	code, d := pushCall(t, c, http.MethodGet, s.HTTP.URL+pushPath, nil)
	if key, err := base64.RawURLEncoding.DecodeString(d.PublicKey); code != http.StatusOK || !d.Enabled || err != nil || len(key) != 65 || len(d.Browsers) != 0 {
		t.Fatalf("status = %d %+v", code, d)
	}
	r := requestJSON(t, c, http.MethodGet, s.HTTP.URL+notifySettingsPath, nil)
	if doc := decodeNotifyDoc(t, mustReadBody(t, r)); !doc.Kinds[2].Available || !doc.Kinds[2].Ready {
		t.Fatalf("push column: %+v", doc.Kinds)
	}

	for name, body := range map[string]map[string]any{
		"http":               newBrowserSubscription(t, "http://fcm.googleapis.com/fcm/send/1"),
		"not a push service": newBrowserSubscription(t, "https://evil.example/fcm/send/1"),
		"another port":       newBrowserSubscription(t, "https://fcm.googleapis.com:8443/fcm/send/1"),
		"no key":             {"endpoint": "https://fcm.googleapis.com/fcm/send/1", "p256dh": "", "auth": "MDEyMzQ1Njc4OWFiY2RlZg"},
		"a short secret":     {"endpoint": "https://fcm.googleapis.com/fcm/send/1", "p256dh": newBrowserSubscription(t, "")["p256dh"], "auth": "c2hvcnQ"},
	} {
		if code, _ := pushCall(t, c, http.MethodPost, s.HTTP.URL+pushPath+"/browsers", body); code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d, want 422", name, code)
		}
	}
	code, d = pushCall(t, c, http.MethodPost, s.HTTP.URL+pushPath+"/browsers", newBrowserSubscription(t, "https://fcm.googleapis.com/fcm/send/alice"))
	if code != http.StatusOK || len(d.Browsers) != 1 || !d.Browsers[0].ThisSession {
		t.Fatalf("register = %d %+v", code, d)
	}
	id := d.Browsers[0].ID

	var res struct {
		Delivered, Removed, Failed int
		Unreachable                bool
	}
	test := func() {
		r := requestJSON(t, c, http.MethodPost, s.HTTP.URL+pushPath+"/test", nil)
		raw := mustReadBody(t, r)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("test = %d %s", r.StatusCode, raw)
		}
		res.Delivered, res.Removed, res.Failed, res.Unreachable = 0, 0, 0, false
		if err := json.Unmarshal([]byte(raw), &res); err != nil {
			t.Fatal(err)
		}
	}
	test()
	if res.Delivered != 1 || len(s.BrowserPush.Sent()) != 1 {
		t.Fatalf("test = %+v, sent %d", res, len(s.BrowserPush.Sent()))
	}
	var n webpush.Notification
	if err := json.Unmarshal(s.BrowserPush.Sent()[0].Payload, &n); err != nil || n.Title != "Pulsix" || n.URL == "" {
		t.Fatalf("test notification %+v, %v", n, err)
	}
	s.BrowserPush.SetErr(webpush.ErrUnreachable)
	test()
	if !res.Unreachable || res.Failed != 1 {
		t.Fatalf("unreachable test = %+v", res)
	}
	if _, d = pushCall(t, c, http.MethodGet, s.HTTP.URL+pushPath, nil); !d.Unreachable {
		t.Fatal("the card does not say the push services are unreachable")
	}
	s.BrowserPush.SetErr(nil)
	test()
	if _, d = pushCall(t, c, http.MethodGet, s.HTTP.URL+pushPath, nil); d.Unreachable {
		t.Fatal("still unreachable after a delivery")
	}

	r = requestJSON(t, c, http.MethodGet, s.HTTP.URL+"/api/v1/auth/me/notification-pushes", nil)
	if raw := mustReadBody(t, r); r.StatusCode != http.StatusOK {
		t.Fatalf("push log = %d %s", r.StatusCode, raw)
	}

	if code, _ := pushCall(t, c, http.MethodDelete, s.HTTP.URL+pushPath+"/browsers/"+uuid.NewString(), nil); code != http.StatusNotFound {
		t.Errorf("removing an unknown browser: %d", code)
	}
	if code, d = pushCall(t, c, http.MethodDelete, s.HTTP.URL+pushPath+"/browsers/"+id, nil); code != http.StatusOK || len(d.Browsers) != 0 {
		t.Fatalf("remove = %d %+v", code, d)
	}
}

// TestPushRoutesAreThePersonsOwn: a person sees and removes only their own
// browsers; turning push on in a browser another person had takes it over
// (R5); confirming on load never does and drops the other's (R6).
func TestPushRoutesAreThePersonsOwn(t *testing.T) {
	s := apitest.New(t)
	alice, bob := s.SeedUser("push-a@example.test", "correct horse battery"), s.SeedUser("push-b@example.test", "correct horse battery")
	s.SeedOrg("push-own", alice)
	ca, cb := s.LoginAs(alice), s.LoginAs(bob)
	sub := newBrowserSubscription(t, "https://fcm.googleapis.com/fcm/send/shared")
	_, d := pushCall(t, ca, http.MethodPost, s.HTTP.URL+pushPath+"/browsers", sub)
	id := d.Browsers[0].ID
	if _, d := pushCall(t, cb, http.MethodGet, s.HTTP.URL+pushPath, nil); len(d.Browsers) != 0 {
		t.Fatalf("bob sees %+v", d.Browsers)
	}
	if code, _ := pushCall(t, cb, http.MethodDelete, s.HTTP.URL+pushPath+"/browsers/"+id, nil); code != http.StatusNotFound {
		t.Fatalf("bob removing alice's browser: %d", code)
	}
	if code, d := pushCall(t, cb, http.MethodPost, s.HTTP.URL+pushPath+"/browsers", sub); code != http.StatusOK || len(d.Browsers) != 1 {
		t.Fatalf("bob turning push on = %d %+v", code, d)
	}
	if pushBrowserCount(t, s, alice) != 0 {
		t.Fatal("alice kept the browser bob took over")
	}
	// Alice signs in to the browser again: the confirmation drops bob's
	// subscription and does not give it to her.
	// Knowing the endpoint without the browser's keys changes nothing
	// (fix round 1, F5).
	forged := newBrowserSubscription(t, sub["endpoint"].(string))
	if code, _ := pushCall(t, ca, http.MethodPost, s.HTTP.URL+pushPath+"/browsers", forged); code != http.StatusConflict {
		t.Fatalf("taking over with other keys = %d, want 409", code)
	}
	if code, _ := pushCall(t, ca, http.MethodPost, s.HTTP.URL+pushPath+"/browsers/confirm", forged); code != http.StatusOK || pushBrowserCount(t, s, bob) != 1 {
		t.Fatalf("a confirmation with other keys = %d and dropped bob's browser", code)
	}
	if code, d := pushCall(t, ca, http.MethodPost, s.HTTP.URL+pushPath+"/browsers/confirm", sub); code != http.StatusOK || len(d.Browsers) != 0 {
		t.Fatalf("alice's confirm = %d %+v", code, d)
	}
	if pushBrowserCount(t, s, bob) != 0 || pushBrowserCount(t, s, alice) != 0 {
		t.Fatal("the confirmation took the browser over or kept bob's")
	}
}

// TestSigningOutRemovesTheBrowser (R6): signing out removes the browser
// the session turned push on in; deactivating the person removes all of
// theirs.
func TestSigningOutRemovesTheBrowser(t *testing.T) {
	s := apitest.New(t)
	alice := s.SeedUser("push-out@example.test", "correct horse battery")
	s.SeedOrg("push-out", alice)
	c := s.LoginAs(alice)
	pushCall(t, c, http.MethodPost, s.HTTP.URL+pushPath+"/browsers", newBrowserSubscription(t, "https://fcm.googleapis.com/fcm/send/out"))
	other := s.LoginAs(alice)
	pushCall(t, other, http.MethodPost, s.HTTP.URL+pushPath+"/browsers", newBrowserSubscription(t, "https://fcm.googleapis.com/fcm/send/other"))
	if r := requestJSON(t, c, http.MethodPost, s.HTTP.URL+"/api/v1/auth/logout", nil); r.StatusCode/100 != 2 {
		t.Fatalf("logout = %d %s", r.StatusCode, mustReadBody(t, r))
	}
	if n := pushBrowserCount(t, s, alice); n != 1 {
		t.Fatalf("%d browsers after signing out one session, want the other session's", n)
	}
	admin := s.SeedUser("push-out-admin@example.test", "correct horse battery")
	if _, err := s.DB.Pool().Exec(t.Context(), "UPDATE users SET instance_admin = true WHERE id = $1", admin); err != nil {
		t.Fatal(err)
	}
	if r := requestJSON(t, s.LoginAs(admin), http.MethodPost, s.HTTP.URL+"/api/v1/admin/users/"+alice.String()+"/deactivate", nil); r.StatusCode != http.StatusOK {
		t.Fatalf("deactivate = %d %s", r.StatusCode, mustReadBody(t, r))
	}
	if n := pushBrowserCount(t, s, alice); n != 0 {
		t.Fatalf("%d browsers after deactivation", n)
	}
}

// TestPushOff (R13): with PULSIX_PUSH=off the card says so, the push
// column is gone and every other push route refuses.
func TestPushOff(t *testing.T) {
	s := apitest.New(t, apitest.WithPushOff())
	alice := s.SeedUser("push-off@example.test", "correct horse battery")
	s.SeedOrg("push-off", alice)
	c := s.LoginAs(alice)
	if code, d := pushCall(t, c, http.MethodGet, s.HTTP.URL+pushPath, nil); code != http.StatusOK || d.Enabled || d.PublicKey != "" {
		t.Fatalf("status = %d %+v", code, d)
	}
	for _, rt := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, pushPath + "/browsers", newBrowserSubscription(t, "https://fcm.googleapis.com/fcm/send/off")},
		{http.MethodPost, pushPath + "/browsers/confirm", newBrowserSubscription(t, "https://fcm.googleapis.com/fcm/send/off")},
		{http.MethodDelete, pushPath + "/browsers/" + uuid.NewString(), nil}, {http.MethodPost, pushPath + "/test", nil},
		{http.MethodGet, "/api/v1/auth/me/notification-pushes", nil},
	} {
		if code, _ := pushCall(t, c, rt.method, s.HTTP.URL+rt.path, rt.body); code != http.StatusNotFound {
			t.Errorf("%s %s = %d, want 404", rt.method, rt.path, code)
		}
	}
	r := requestJSON(t, c, http.MethodGet, s.HTTP.URL+notifySettingsPath, nil)
	if doc := decodeNotifyDoc(t, mustReadBody(t, r)); doc.Kinds[2].Available {
		t.Fatal("push column shown while push is off")
	}
}

// TestPushColumnOnTheDefaultsPages (R19): with push on, the organization's
// defaults page has a push cell per event, on for run requests, devices
// and critical alerts (R17).
func TestPushColumnOnTheDefaultsPages(t *testing.T) {
	s := apitest.New(t)
	alice := s.SeedUser("push-defaults@example.test", "correct horse battery")
	s.SeedOrg("push-defaults", alice)
	r := requestJSON(t, s.LoginAs(alice), http.MethodGet, s.HTTP.URL+"/api/v1/orgs/push-defaults/settings/notification-defaults", nil)
	raw := mustReadBody(t, r)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET = %d %s", r.StatusCode, raw)
	}
	d := decodeDefaults(t, raw)
	if d.cellsOf("push") != 7 {
		t.Fatalf("push cells = %d", d.cellsOf("push"))
	}
	for e, want := range map[string]bool{"run_request_waiting": true, "device_waiting": true, "alert_critical": true, "alert_warning": false, "run_failed": false} {
		if _, _, on := d.cell(t, e, "push"); on != want {
			t.Errorf("push default for %s = %v, want %v", e, on, want)
		}
	}
}

// TestPushLimitsAndThePersonsOwnNotice (fix round 1, F2): the test and
// turning browsers on are rate-limited per person, and one person's
// unreachable push service does not put the notice on anyone else's card.
func TestPushLimitsAndThePersonsOwnNotice(t *testing.T) {
	s := apitest.New(t)
	alice, bob := s.SeedUser("push-limit-a@example.test", "correct horse battery"), s.SeedUser("push-limit-b@example.test", "correct horse battery")
	s.SeedOrg("push-limit", alice)
	ca, cb := s.LoginAs(alice), s.LoginAs(bob)
	pushCall(t, ca, http.MethodPost, s.HTTP.URL+pushPath+"/browsers", newBrowserSubscription(t, "https://fcm.googleapis.com/fcm/send/limit-a"))
	pushCall(t, cb, http.MethodPost, s.HTTP.URL+pushPath+"/browsers", newBrowserSubscription(t, "https://fcm.googleapis.com/fcm/send/limit-b"))
	s.BrowserPush.SetErr(webpush.ErrUnreachable)
	if r := requestJSON(t, ca, http.MethodPost, s.HTTP.URL+pushPath+"/test", nil); r.StatusCode != http.StatusOK {
		t.Fatalf("test = %d %s", r.StatusCode, mustReadBody(t, r))
	}
	if _, d := pushCall(t, ca, http.MethodGet, s.HTTP.URL+pushPath, nil); !d.Unreachable {
		t.Error("alice's card does not say unreachable")
	}
	if _, d := pushCall(t, cb, http.MethodGet, s.HTTP.URL+pushPath, nil); d.Unreachable {
		t.Error("bob's card says unreachable after alice's test")
	}
	s.BrowserPush.SetErr(nil)
	codes := map[int]int{}
	for range 12 {
		r := requestJSON(t, ca, http.MethodPost, s.HTTP.URL+pushPath+"/test", nil)
		_ = mustReadBody(t, r)
		codes[r.StatusCode]++
	}
	if codes[http.StatusTooManyRequests] == 0 || codes[http.StatusOK] != 9 {
		t.Fatalf("12 more tests after one = %v, want 9 more allowed then 429", codes)
	}
	for i := range 12 {
		code, _ := pushCall(t, cb, http.MethodPost, s.HTTP.URL+pushPath+"/browsers", newBrowserSubscription(t, fmt.Sprintf("https://fcm.googleapis.com/fcm/send/many-%d", i)))
		if want := http.StatusOK; i >= 9 {
			want = http.StatusTooManyRequests
			if code != want {
				t.Fatalf("registration %d = %d, want %d", i+2, code, want)
			}
		} else if code != want {
			t.Fatalf("registration %d = %d", i+2, code)
		}
	}
}
