package api_test

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"net/http"
	"strings"
	"testing"
)

type statusAppearanceOut struct {
	Page struct {
		AccentColor string `json:"accent_color"`
		AccentText  string `json:"accent_text"`
		Indexable   bool   `json:"indexable"`
		LogoHash    string `json:"logo_hash"`
		Labels      struct {
			EN map[string]string `json:"en"`
			DE map[string]string `json:"de"`
		} `json:"labels"`
	} `json:"page"`
	LabelDefaults struct {
		EN map[string]string `json:"en"`
		DE map[string]string `json:"de"`
	} `json:"label_defaults"`
}

func smallPNG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 20, 10))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestStatusPageAppearanceAPI (plan 5C-1 R11, R12): appearance and logo
// are set apart from the general settings, checked by the service,
// readable by viewers, written by operators, and audited.
func TestStatusPageAppearanceAPI(t *testing.T) {
	f := newChecksFixture(t, "sp-look")
	var page statusPageOut
	statusCall(t, f.operatorC, http.MethodPost, f.statusPagesURL(), map[string]any{"name": "Look", "slug": "sp-look"}, http.StatusCreated, &page)
	pageURL := f.statusPagesURL() + "/" + page.Page.ID

	var got statusAppearanceOut
	statusCall(t, f.viewerC, http.MethodGet, pageURL, nil, http.StatusOK, &got)
	if got.Page.AccentColor != "" || got.Page.Indexable || got.Page.LogoHash != "" || got.LabelDefaults.EN["banner"] != "All systems operational" || got.LabelDefaults.DE["outage"] != "Ausfall" {
		t.Fatalf("new page = %+v", got)
	}

	body := map[string]any{"accent_color": "#FFD400", "indexable": true, "labels": map[string]any{"en": map[string]any{"outage": "Down"}, "de": map[string]any{"banner": "Alles gut"}}}
	statusCall(t, f.viewerC, http.MethodPut, pageURL+"/appearance", body, http.StatusForbidden, nil)
	statusCall(t, f.operatorC, http.MethodPut, pageURL+"/appearance", body, http.StatusOK, &got)
	if got.Page.AccentColor != "#ffd400" || got.Page.AccentText != "black" || !got.Page.Indexable || got.Page.Labels.EN["outage"] != "Down" || got.Page.Labels.DE["banner"] != "Alles gut" {
		t.Fatalf("after appearance = %+v", got)
	}
	statusCall(t, f.operatorC, http.MethodPut, pageURL+"/appearance", map[string]any{"accent_color": "teal"}, http.StatusUnprocessableEntity, nil)
	statusCall(t, f.operatorC, http.MethodPut, pageURL+"/appearance",
		map[string]any{"labels": map[string]any{"en": map[string]any{"outage": strings.Repeat("x", 41)}}}, http.StatusUnprocessableEntity, nil)
	// The general settings keep the appearance.
	statusCall(t, f.operatorC, http.MethodPut, pageURL, map[string]any{"name": "Look", "slug": "sp-look", "published": true}, http.StatusOK, &got)
	if got.Page.AccentColor != "#ffd400" || !got.Page.Indexable {
		t.Fatalf("a general update dropped the appearance: %+v", got)
	}

	// The logo: viewers cannot set it, a GIF is refused, a PNG is kept and
	// read back as the stored PNG.
	raw := smallPNG(t)
	logoBody := map[string]any{"data": base64.StdEncoding.EncodeToString(raw)}
	statusCall(t, f.viewerC, http.MethodPut, pageURL+"/logo", logoBody, http.StatusForbidden, nil)
	statusCall(t, f.operatorC, http.MethodGet, pageURL+"/logo", nil, http.StatusNotFound, nil)
	statusCall(t, f.operatorC, http.MethodPut, pageURL+"/logo", map[string]any{"data": base64.StdEncoding.EncodeToString([]byte("GIF89a....."))}, http.StatusUnprocessableEntity, nil)
	statusCall(t, f.operatorC, http.MethodPut, pageURL+"/logo", map[string]any{"data": "not base64!"}, http.StatusUnprocessableEntity, nil)
	// The route reads no more than a 256 KB file needs (fix round 1,
	// finding 7).
	statusCall(t, f.operatorC, http.MethodPut, pageURL+"/logo", map[string]any{"data": strings.Repeat("A", 380<<10)}, http.StatusRequestEntityTooLarge, nil)
	statusCall(t, f.operatorC, http.MethodPut, pageURL+"/logo", logoBody, http.StatusOK, &got)
	if len(got.Page.LogoHash) != 64 {
		t.Fatalf("logo hash = %q", got.Page.LogoHash)
	}
	var logo struct {
		Data   string `json:"data"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
	}
	statusCall(t, f.viewerC, http.MethodGet, pageURL+"/logo", nil, http.StatusOK, &logo)
	stored, err := base64.StdEncoding.DecodeString(logo.Data)
	if err != nil || !bytes.HasPrefix(stored, []byte("\x89PNG")) || logo.Width != 20 || logo.Height != 10 {
		t.Fatalf("logo read back: %v %dx%d", err, logo.Width, logo.Height)
	}
	// The public page serves it.
	resp, err := http.Get(f.s.HTTP.URL + "/status/sp-look/logo")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("public logo = %d %v", resp.StatusCode, resp.Header)
	}
	_ = resp.Body.Close()

	statusCall(t, f.viewerC, http.MethodDelete, pageURL+"/logo", nil, http.StatusForbidden, nil)
	statusCall(t, f.operatorC, http.MethodDelete, pageURL+"/logo", nil, http.StatusOK, &got)
	if got.Page.LogoHash != "" {
		t.Fatal("the logo outlived its removal")
	}
	statusCall(t, f.operatorC, http.MethodDelete, pageURL+"/logo", nil, http.StatusNotFound, nil)

	actions := f.auditActionsFor(t, "status_page", page.Page.ID)
	if actions["PUT updateStatusPageAppearance"] != 1 || actions["PUT setStatusPageLogo"] != 1 || actions["DELETE removeStatusPageLogo"] != 1 {
		t.Fatalf("audit trail = %+v", actions)
	}
	if !f.activityHas(t, `changed the appearance of status page "Look": accent #ffd400, search engines may index it, 2 label overrides`) {
		t.Fatal("the appearance change is not described")
	}
}
