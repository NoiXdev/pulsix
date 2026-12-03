package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// refusalCase is one request a route refuses before or at its service.
type refusalCase struct {
	name    string
	client  func(f runFixture) *http.Client
	method  string
	path    string
	body    any
	ifMatch string
	want    int
	wantMsg string
}

func runRefusals(t *testing.T, f runFixture, cases []refusalCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			headers := map[string]string{}
			if tc.ifMatch != "" {
				headers["If-Match"] = tc.ifMatch
			}
			resp := requestWithHeaders(t, tc.client(f), tc.method, f.s.HTTP.URL+"/api/v1/orgs/"+f.orgSlug+tc.path, tc.body, headers)
			body := mustReadBody(t, resp)
			if resp.StatusCode != tc.want || !strings.Contains(body, tc.wantMsg) {
				t.Fatalf("%s %s = %d %s, want %d containing %q", tc.method, tc.path, resp.StatusCode, body, tc.want, tc.wantMsg)
			}
		})
	}
}

func admin(f runFixture) *http.Client  { return f.adminC }
func viewer(f runFixture) *http.Client { return f.viewerC }

// TestInventoryAcceptRefusals: accepting the assistant's inventory values
// needs inventory write, well-formed ids and the ETag of the version the
// person reviewed; an unknown group is a 404.
func TestInventoryAcceptRefusals(t *testing.T) {
	f := newRunFixture(t, "inv-accept-refusals")
	group, host := uuid.Must(uuid.NewV7()).String(), f.hostA.String()
	keys := map[string]any{"keys": []string{"app_port"}}
	var cases []refusalCase
	for _, route := range []struct{ name, path string }{
		{"vars", "/inventory/groups/" + group + "/vars/accept"},
		{"defaults", "/inventory/groups/" + group + "/schema/accept"},
		{"member", "/inventory/groups/" + group + "/members/" + host + "/accept"},
	} {
		cases = append(cases,
			refusalCase{name: route.name + "/viewer", client: viewer, method: http.MethodPost, path: route.path, body: keys, ifMatch: `"1"`, want: http.StatusForbidden},
			refusalCase{name: route.name + "/malformed group id", client: admin, method: http.MethodPost,
				path: strings.Replace(route.path, group, "not-a-uuid", 1), body: keys, ifMatch: `"1"`, want: http.StatusBadRequest, wantMsg: "group id"},
			refusalCase{name: route.name + "/no If-Match", client: admin, method: http.MethodPost, path: route.path, body: keys, want: http.StatusPreconditionRequired},
			refusalCase{name: route.name + "/unknown group", client: admin, method: http.MethodPost, path: route.path, body: keys, ifMatch: `"1"`, want: http.StatusNotFound},
		)
	}
	cases = append(cases, refusalCase{name: "member/malformed host id", client: admin, method: http.MethodPost,
		path: "/inventory/groups/" + group + "/members/not-a-uuid/accept", body: keys, ifMatch: `"1"`, want: http.StatusBadRequest, wantMsg: "host id"})
	runRefusals(t, f, cases)
}

// TestEnrollmentPreviewRefusals: the enrollment previews need well-formed
// ids and answer 404 for a template or a run the organization does not
// have.
func TestEnrollmentPreviewRefusals(t *testing.T) {
	f := newRunFixture(t, "enroll-preview-refusals")
	unknown := uuid.Must(uuid.NewV7()).String()
	runRefusals(t, f, []refusalCase{
		{name: "template id malformed", client: admin, method: http.MethodGet, path: "/job-templates/not-a-uuid/enrollment-preview",
			want: http.StatusBadRequest, wantMsg: "template id"},
		{name: "host id malformed", client: admin, method: http.MethodGet, path: "/job-templates/" + f.templateID.String() + "/enrollment-preview?host_id=nope",
			want: http.StatusBadRequest, wantMsg: "host_id"},
		{name: "unknown template, one host", client: admin, method: http.MethodGet, path: "/job-templates/" + unknown + "/enrollment-preview?host_id=" + f.hostA.String(),
			want: http.StatusNotFound},
		{name: "job id malformed", client: admin, method: http.MethodGet, path: "/jobs/not-a-uuid/enrollment-preview",
			want: http.StatusBadRequest, wantMsg: "job id"},
		{name: "unknown job", client: admin, method: http.MethodGet, path: "/jobs/" + unknown + "/enrollment-preview",
			want: http.StatusNotFound},
	})
}

// TestDeviceNotificationsRefusals: a malformed rotation id is the caller's
// 400 before anything is stored, and so is a rotation the organization
// does not have, with a delivery window or without.
func TestDeviceNotificationsRefusals(t *testing.T) {
	f := newRunFixture(t, "dn-refusals")
	window := map[string]any{"cron": "0 9 * * 1-5", "duration_seconds": 3600, "timezone": "Europe/Berlin"}
	runRefusals(t, f, []refusalCase{
		{name: "rotation id malformed", client: admin, method: http.MethodPut, path: "/device-notifications",
			body: map[string]any{"channels": []string{}, "rotation_id": "nope"}, want: http.StatusBadRequest, wantMsg: "rotation id"},
		{name: "unknown rotation with a window", client: admin, method: http.MethodPut, path: "/device-notifications",
			body: map[string]any{"channels": []string{}, "rotation_id": uuid.Must(uuid.NewV7()).String(), "window": window}, want: http.StatusBadRequest},
	})
}
