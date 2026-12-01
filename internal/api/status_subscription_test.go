package api_test

import (
	"net/http"
	"net/url"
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
	if !f.activityHas(t, `removed a subscriber of status page "Subs"`) || f.activityHas(t, "visitor@subs.example") || f.activityHas(t, "subs.example/privacy") {
		t.Fatal("the activity names an address or misses the removal")
	}
}
