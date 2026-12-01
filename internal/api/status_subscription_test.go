package api_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type statusSubsOut struct {
	Enabled           bool   `json:"enabled"`
	PrivacyURL        string `json:"privacy_url"`
	Available         bool   `json:"available"`
	UnavailableReason string `json:"unavailable_reason"`
	Confirmed         int    `json:"confirmed"`
	Pending           int    `json:"pending"`
}

type statusSubscribersOut struct {
	Subscribers []struct {
		ID    string `json:"id"`
		Email string `json:"email"`
		State string `json:"state"`
	} `json:"subscribers"`
}

// TestStatusSubscriptionsAPI (plan 5C-3 R9, R14): readers see the switch
// and the counts, operators also the addresses; turning subscriptions on
// needs mail settings; a visitor subscribes on the public page; removing a
// subscriber is audited without the address.
func TestStatusSubscriptionsAPI(t *testing.T) {
	f := newChecksFixture(t, "sp-subs")
	var page statusPageOut
	statusCall(t, f.operatorC, http.MethodPost, f.statusPagesURL(), map[string]any{"name": "Subs", "slug": "sp-subs"}, http.StatusCreated, &page)
	pageURL := f.statusPagesURL() + "/" + page.Page.ID
	statusCall(t, f.operatorC, http.MethodPut, pageURL, map[string]any{"name": "Subs", "slug": "sp-subs", "published": true}, http.StatusOK, nil)

	var got statusSubsOut
	statusCall(t, f.viewerC, http.MethodGet, pageURL+"/subscriptions", nil, http.StatusOK, &got)
	if got.Enabled || !got.Available || got.Confirmed+got.Pending != 0 {
		t.Fatalf("initially = %+v", got)
	}
	on := map[string]any{"enabled": true, "privacy_url": "https://subs.example/privacy"}
	statusCall(t, f.viewerC, http.MethodPut, pageURL+"/subscriptions", on, http.StatusForbidden, nil)
	f.s.Mail.SetConfigured(false)
	statusCall(t, f.operatorC, http.MethodGet, pageURL+"/subscriptions", nil, http.StatusOK, &got)
	if got.Available || got.UnavailableReason != "mail_not_configured" {
		t.Fatalf("without mail = %+v", got)
	}
	statusCall(t, f.operatorC, http.MethodPut, pageURL+"/subscriptions", on, http.StatusUnprocessableEntity, nil)
	f.s.Mail.SetConfigured(true)
	statusCall(t, f.operatorC, http.MethodPut, pageURL+"/subscriptions", map[string]any{"enabled": true, "privacy_url": "javascript:x"}, http.StatusUnprocessableEntity, nil)
	statusCall(t, f.operatorC, http.MethodPut, pageURL+"/subscriptions", on, http.StatusOK, &got)
	if !got.Enabled || got.PrivacyURL != "https://subs.example/privacy" {
		t.Fatalf("turned on = %+v", got)
	}

	// A visitor subscribes on the public page (the main listener).
	resp, err := http.PostForm(f.s.HTTP.URL+"/status/sp-subs", url.Values{"email": {"visitor@subs.example"}})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("subscribe = %d", resp.StatusCode)
	}
	statusCall(t, f.viewerC, http.MethodGet, pageURL+"/subscriptions", nil, http.StatusOK, &got)
	if got.Pending != 1 {
		t.Fatalf("after subscribing = %+v", got)
	}
	statusCall(t, f.viewerC, http.MethodGet, pageURL+"/subscribers", nil, http.StatusForbidden, nil)
	var list statusSubscribersOut
	statusCall(t, f.operatorC, http.MethodGet, pageURL+"/subscribers", nil, http.StatusOK, &list)
	if len(list.Subscribers) != 1 || list.Subscribers[0].Email != "visitor@subs.example" || list.Subscribers[0].State != "pending" {
		t.Fatalf("subscribers = %+v", list)
	}
	sub := pageURL + "/subscribers/" + list.Subscribers[0].ID
	statusCall(t, f.viewerC, http.MethodDelete, sub, nil, http.StatusForbidden, nil)
	statusCall(t, f.operatorC, http.MethodDelete, sub, nil, http.StatusOK, &got)
	if got.Pending != 0 {
		t.Fatalf("after removing = %+v", got)
	}
	statusCall(t, f.operatorC, http.MethodDelete, sub, nil, http.StatusNotFound, nil)

	actions := f.auditActionsFor(t, "status_page", page.Page.ID)
	if actions["PUT updateStatusPageSubscriptions"] != 1 || actions["DELETE removeStatusPageSubscriber"] != 1 {
		t.Fatalf("audit trail = %+v", actions)
	}
	if raw := activityRaw(t, f); !strings.Contains(raw, `removed a subscriber of status page "Subs"`) || strings.Contains(raw, "visitor@") {
		t.Fatalf("the activity names an address or misses the removal: %s", raw)
	}
}

// subscribedPage makes an operator's page with subscriptions on and one
// visitor subscribed, answering the page's admin URL.
func subscribedPage(t *testing.T, f checksFixture, slug, address string) string {
	t.Helper()
	var page statusPageOut
	statusCall(t, f.operatorC, http.MethodPost, f.statusPagesURL(), map[string]any{"name": "Subs " + slug, "slug": slug}, http.StatusCreated, &page)
	pageURL := f.statusPagesURL() + "/" + page.Page.ID
	statusCall(t, f.operatorC, http.MethodPut, pageURL, map[string]any{"name": "Subs " + slug, "slug": slug, "published": true}, http.StatusOK, nil)
	statusCall(t, f.operatorC, http.MethodPut, pageURL+"/subscriptions", map[string]any{"enabled": true}, http.StatusOK, nil)
	resp, err := http.PostForm(f.s.HTTP.URL+"/status/"+slug, url.Values{"email": {address}})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("subscribe = %d", resp.StatusCode)
	}
	return pageURL
}

// TestStatusSubscriptionsCrossOrgAPI (fix round 1, M5): another
// organization's page or subscriber id is a 404 on every subscription
// route, deletes nothing and names no address.
func TestStatusSubscriptionsCrossOrgAPI(t *testing.T) {
	f := newChecksFixture(t, "sp-subs-x")
	pageURL := subscribedPage(t, f, "sp-subs-x", "victim@subs-x.example")
	var list statusSubscribersOut
	statusCall(t, f.operatorC, http.MethodGet, pageURL+"/subscribers", nil, http.StatusOK, &list)
	if len(list.Subscribers) != 1 {
		t.Fatalf("subscribers = %+v", list)
	}
	pageID := pageURL[strings.LastIndex(pageURL, "/")+1:]

	otherOwner := f.s.SeedUser("sp-subs-x-other@example.test", "correct horse battery")
	f.s.SeedOrg("sp-subs-x-other", otherOwner)
	c := f.s.LoginAs(otherOwner)
	otherBase := f.s.HTTP.URL + "/api/v1/orgs/sp-subs-x-other/status-pages"
	var own statusPageOut
	statusCall(t, c, http.MethodPost, otherBase, map[string]any{"name": "Own", "slug": "sp-subs-x-own"}, http.StatusCreated, &own)
	for _, r := range []struct {
		method, url string
		body        any
	}{
		{http.MethodGet, otherBase + "/" + pageID + "/subscriptions", nil},
		{http.MethodPut, otherBase + "/" + pageID + "/subscriptions", map[string]any{"enabled": false}},
		{http.MethodGet, otherBase + "/" + pageID + "/subscribers", nil},
		{http.MethodDelete, otherBase + "/" + pageID + "/subscribers/" + list.Subscribers[0].ID, nil},
		{http.MethodDelete, otherBase + "/" + own.Page.ID + "/subscribers/" + list.Subscribers[0].ID, nil},
	} {
		resp := requestJSON(t, c, r.method, r.url, r.body)
		body := mustReadBody(t, resp)
		if resp.StatusCode != http.StatusNotFound || strings.Contains(body, "victim") {
			t.Fatalf("%s %s = %d %s", r.method, r.url, resp.StatusCode, body)
		}
	}
	statusCall(t, f.operatorC, http.MethodGet, pageURL+"/subscribers", nil, http.StatusOK, &list)
	var got statusSubsOut
	statusCall(t, f.operatorC, http.MethodGet, pageURL+"/subscriptions", nil, http.StatusOK, &got)
	if len(list.Subscribers) != 1 || !got.Enabled {
		t.Fatalf("after the other organization's calls: %+v %+v", list, got)
	}
}

// TestSubscriptionAuditHasNoAddress (plan Review Focus; fix round 1, M5):
// turning subscriptions on and removing a subscriber are audited with
// counts, never with the address.
func TestSubscriptionAuditHasNoAddress(t *testing.T) {
	f := newChecksFixture(t, "sp-subs-audit")
	pageURL := subscribedPage(t, f, "sp-subs-audit", "audited-person@subs-audit.example")
	var list statusSubscribersOut
	statusCall(t, f.operatorC, http.MethodGet, pageURL+"/subscribers", nil, http.StatusOK, &list)
	statusCall(t, f.operatorC, http.MethodDelete, pageURL+"/subscribers/"+list.Subscribers[0].ID, nil, http.StatusOK, nil)
	raw := activityRaw(t, f)
	if !strings.Contains(raw, "turned visitor e-mail subscriptions") || !strings.Contains(raw, "removed a subscriber of status page") ||
		!strings.Contains(raw, `"pending"`) {
		t.Fatalf("the activity misses the changes or their counts: %s", raw)
	}
	for _, s := range []string{"audited-person", "subs-audit.example"} {
		if strings.Contains(raw, s) {
			t.Fatalf("the activity names %q", s)
		}
	}
}

// activityRaw is every audit event of the organization, summary and meta,
// as text.
func activityRaw(t *testing.T, f checksFixture) string {
	t.Helper()
	var raw string
	if err := f.s.DB.Pool().QueryRow(context.Background(),
		`SELECT coalesce(string_agg(summary || ' ' || meta::text, E'\n'), '') FROM audit_events WHERE org_id = $1`, f.orgID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	return raw
}
