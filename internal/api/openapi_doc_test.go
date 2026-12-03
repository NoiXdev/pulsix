package api

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/auth"
)

// TestDocument verifies Document produces a well-formed OpenAPI document
// that actually describes the API surface — not just any valid JSON — so a
// regression that silently stopped registering routes (or broke the
// marshal) would fail this test rather than only surfacing much later, as
// a confusing diff in the generated TypeScript client.
func TestDocument(t *testing.T) {
	doc, err := Document()
	if err != nil {
		t.Fatalf("Document() error = %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(doc, &parsed); err != nil {
		t.Fatalf("Document() did not produce valid JSON: %v", err)
	}

	if parsed["openapi"] == nil {
		t.Error("Document() output missing top-level \"openapi\" version field")
	}

	paths, ok := parsed["paths"].(map[string]any)
	if !ok {
		t.Fatal("Document() output missing a \"paths\" object")
	}

	for _, want := range []string{
		"/api/v1/auth/login",
		"/api/v1/setup/status",
		"/api/v1/orgs/{org}/hosts",
		"/api/v1/orgs/{org}/hosts/{id}/tags",
		"/api/v1/orgs/{org}/members",
		"/api/v1/orgs/{org}/activity",
		"/api/v1/orgs/{org}/tokens",
		"/api/v1/auth/passkeys/login/finish",
		"/api/v1/orgs/{org}/repos",
		"/api/v1/orgs/{org}/repos/{id}",
		"/api/v1/orgs/{org}/repos/{id}/sync",
		"/api/v1/orgs/{org}/playbooks",
		"/api/v1/orgs/{org}/playbooks/{id}",
		"/api/v1/orgs/{org}/job-templates",
		"/api/v1/orgs/{org}/job-templates/{id}",
		"/api/v1/orgs/{org}/schedules",
		"/api/v1/orgs/{org}/triggers",
		"/api/v1/orgs/{org}/triggers/{id}",
		"/api/v1/orgs/{org}/triggers/{id}/rotate-secret",
		"/api/v1/orgs/{org}/triggers/{id}/test",
		"/api/v1/orgs/{org}/triggers/{id}/deliveries",
		"/api/v1/hooks/jobs/{id}",
		"/api/v1/hooks/repos/{id}",
	} {
		if _, ok := paths[want]; !ok {
			t.Errorf("Document() paths missing %q", want)
		}
	}

	// Called twice: Document must not depend on package-level mutable state
	// that only survives one call (a real risk given registerRoutes builds
	// on a fresh huma.API every time, but a subtle bug could still leak
	// state through a shared registry).
	doc2, err := Document()
	if err != nil {
		t.Fatalf("Document() second call error = %v", err)
	}
	if !strings.Contains(string(doc2), `"openapi"`) {
		t.Error("Document() second call did not produce a document")
	}
}

// TestAlertDetailDTOSchemaCarriesEveryAlertField guards a gap a JSON
// round-trip test cannot see: AlertDetailDTO (alert_handlers.go) embeds
// AlertDTO anonymously to share one field set between the list and detail
// routes. huma's own schema builder (schema.go's getFields) skips an
// anonymous field whose NAME — which, for an embedded field, is the
// embedded type's own name — is unexported, the same rule normal struct
// fields follow. encoding/json does not share that rule: it promotes an
// unexported-TYPE embed's exported fields regardless, so the wire shape
// was always correct and only the generated OpenAPI document — and with
// it, the TypeScript client Task 10 depends on — silently lost every
// field but timeline. Keeping AlertDTO exported is what fixes this; this
// test is what stops it coming back quietly.
func TestAlertDetailDTOSchemaCarriesEveryAlertField(t *testing.T) {
	doc, err := Document()
	if err != nil {
		t.Fatalf("Document() error = %v", err)
	}
	var parsed struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]any `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(doc, &parsed); err != nil {
		t.Fatalf("Document() did not produce valid JSON: %v", err)
	}
	detail, ok := parsed.Components.Schemas["AlertDetailDTO"]
	if !ok {
		t.Fatal(`Document() components.schemas missing "AlertDetailDTO"`)
	}
	for _, field := range []string{"id", "host_id", "host_name", "scope", "opened_at", "severity", "peak_severity", "timeline"} {
		if _, ok := detail.Properties[field]; !ok {
			t.Errorf("AlertDetailDTO schema missing %q — an embedded DTO's own fields were dropped from the OpenAPI document (properties: %+v)", field, detail.Properties)
		}
	}
}

// TestAdminUserDetailDTOSchemaCarriesEveryUserField is the same guard for
// the account page (backlog 7.74): AdminUserDetailDTO embeds AdminUserDTO,
// and the SPA reads the embedded fields from the generated client.
func TestAdminUserDetailDTOSchemaCarriesEveryUserField(t *testing.T) {
	doc, err := Document()
	if err != nil {
		t.Fatalf("Document() error = %v", err)
	}
	var parsed struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]any `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(doc, &parsed); err != nil {
		t.Fatalf("Document() did not produce valid JSON: %v", err)
	}
	detail, ok := parsed.Components.Schemas["AdminUserDetailDTO"]
	if !ok {
		t.Fatal(`Document() components.schemas missing "AdminUserDetailDTO"`)
	}
	for _, field := range []string{"id", "email", "display_name", "instance_admin", "state", "org_count", "last_sign_in_at", "memberships", "factors"} {
		if _, ok := detail.Properties[field]; !ok {
			t.Errorf("AdminUserDetailDTO schema missing %q (properties: %+v)", field, detail.Properties)
		}
	}
}

// TestCheckPluginEnumsNameEveryPlugin: the read-side DTOs carry the plugin
// as a closed enum the generated SPA types are built from, so a plugin the
// manager accepts but these enums leave out would type-check as impossible
// in the GUI (backlog 3.7 added network and uptime). Every schema with an
// enum-typed plugin property must list exactly the plugins internal/checks
// accepts.
func TestCheckPluginEnumsNameEveryPlugin(t *testing.T) {
	doc, err := Document()
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]struct {
					Enum schemaEnum `json:"enum"`
				} `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(doc, &parsed); err != nil {
		t.Fatal(err)
	}
	want := []string{"cpu", "memory", "disk", "service", "network", "uptime", "docker", "temperature", "smart", "raid", "zfs", "postgres", "mysql", "redis", "nginx", "apache", "caddy", "phpfpm", "script", "proxmox", "icmp", "tcp", "http", "tls", "dns", "snmp"}
	found := 0
	for name, schema := range parsed.Components.Schemas {
		plugin, ok := schema.Properties["plugin"]
		if !ok || len(plugin.Enum) == 0 {
			continue
		}
		found++
		if strings.Join(plugin.Enum, ",") != strings.Join(want, ",") {
			t.Errorf("%s.plugin enum = %v, want %v", name, plugin.Enum, want)
		}
	}
	if found < 3 {
		t.Fatalf("schemas with a plugin enum = %d, want at least the three check DTOs", found)
	}
}

// schemaEnum decodes a schema's enum as strings. Most enums are strings;
// a numeric one (retention_days: 30, 90, 365) decodes as its JSON text.
type schemaEnum []string

func (e *schemaEnum) UnmarshalJSON(b []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	out := make(schemaEnum, len(raw))
	for i, r := range raw {
		if err := json.Unmarshal(r, &out[i]); err != nil {
			out[i] = string(r)
		}
	}
	*e = out
	return nil
}

// TestStubAuthServiceDoesNothing: the document's stand-in for the auth
// service answers every call with nothing and touches nothing, so a route
// that called it while the document is built could not act on anything.
func TestStubAuthServiceDoesNothing(t *testing.T) {
	var s AuthService = stubAuthService{}
	ctx := t.Context()
	if res, err := s.Login(ctx, "user@example.test", "pw"); err != nil || !reflect.DeepEqual(res, auth.LoginResult{}) {
		t.Fatalf("Login = %+v, %v", res, err)
	}
	if err := s.VerifyOwnPassword(ctx, uuid.Nil, "pw"); err != nil {
		t.Fatalf("VerifyOwnPassword = %v", err)
	}
	if err := s.Logout(ctx, auth.Principal{}); err != nil {
		t.Fatalf("Logout = %v", err)
	}
	if u, err := s.Me(ctx, auth.Principal{}); err != nil || !reflect.DeepEqual(u, auth.User{}) {
		t.Fatalf("Me = %+v, %v", u, err)
	}
	if err := s.SetLocale(ctx, uuid.Nil, nil); err != nil {
		t.Fatalf("SetLocale = %v", err)
	}
}
