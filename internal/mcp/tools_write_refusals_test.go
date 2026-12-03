package mcp_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

// TestWriteToolsRefuseUnknownAndMalformedTargets: an id that is not an id,
// or names nothing in the organization, and a schema that does not decode
// are tool errors that say so, and nothing is written.
func TestWriteToolsRefuseUnknownAndMalformedTargets(t *testing.T) {
	f := newOrgFixture(t)
	cs := mustConnect(t, f.s, f.token)
	g, h, tmpl := f.group.String(), f.host.String(), f.template.String()
	unknown := uuid.NewString()

	cases := []struct {
		name, tool string
		args       map[string]any
		want       string
	}{
		{"schema of a malformed group id", "set_group_schema", map[string]any{"group_id": "not-an-id", "schema": secretSchema}, `"not-an-id" is not a valid id`},
		{"schema of an unknown group", "set_group_schema", map[string]any{"group_id": unknown, "schema": secretSchema}, "not found"},
		{"schema that does not decode", "set_group_schema", map[string]any{"group_id": g, "schema": map[string]any{"fields": "app_user"}}, "decode schema"},
		{"vars of an unknown group", "set_group_vars", map[string]any{"group_id": unknown, "vars": map[string]any{"app_user": "x"}}, "not found"},
		{"member of an unknown group", "add_group_member", map[string]any{"group_id": unknown, "host_id": h}, "not found"},
		{"unknown template", "update_job_template", map[string]any{"template_id": unknown, "fields": map[string]any{"limit": "x"}}, "not found"},
		{"template schema that does not decode", "update_job_template", map[string]any{"template_id": tmpl, "fields": map[string]any{"extra_vars_schema": map[string]any{"fields": 5}}}, "decode schema"},
		{"new template with a schema that does not decode", "create_job_template", map[string]any{
			"name": "bad", "playbook_id": f.playbook.String(), "extra_vars": map[string]any{"a": 1}, "extra_vars_schema": map[string]any{"fields": true},
		}, "decode schema"},
		{"jump host that does not exist", "set_host_ssh", map[string]any{"host_id": h, "username": "root", "bastion_mode": "explicit", "bastion_id": unknown}, "jump host"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			text, isErr := call(t, cs, c.tool, c.args)
			if !isErr || !strings.Contains(strings.ToLower(text), c.want) {
				t.Fatalf("%s = %v %q, want a tool error containing %q", c.tool, isErr, text, c.want)
			}
		})
	}

	gv, err := f.s.Deps.Inventory.GetGroup(f.scoped, f.org, f.group)
	if err != nil {
		t.Fatal(err)
	}
	if len(gv.Schema.Fields) != 0 {
		t.Fatalf("the group's schema changed to %+v", gv.Schema)
	}
	tv, err := f.s.Deps.Templates.Get(f.scoped, f.org, f.template)
	if err != nil {
		t.Fatal(err)
	}
	if tv.ExtraVarsSchema != nil || tv.Limit != "" {
		t.Fatalf("the template changed to %+v", tv)
	}
}

// TestJobTemplateExtraVarsThroughTheTools: a template created with typed
// extra vars keeps them; a later change keeps the secret field's type,
// and a change that leaves extra vars alone passes on a template that has
// none.
func TestJobTemplateExtraVarsThroughTheTools(t *testing.T) {
	f := newOrgFixture(t)
	cs := mustConnect(t, f.s, f.token)

	var created struct {
		Template struct {
			ID        string         `json:"id"`
			ExtraVars map[string]any `json:"extra_vars"`
		} `json:"template"`
	}
	callOK(t, cs, "create_job_template", map[string]any{
		"name": "with-vars", "playbook_id": f.playbook.String(),
		"extra_vars":        map[string]any{"app_user": "deploy"},
		"extra_vars_schema": secretSchema,
	}, &created)
	if created.Template.ExtraVars["app_user"] != "deploy" {
		t.Fatalf("created template's extra vars = %v", created.Template.ExtraVars)
	}

	text, isErr := call(t, cs, "update_job_template", map[string]any{"template_id": created.Template.ID, "fields": map[string]any{
		"extra_vars_schema": map[string]any{"fields": []any{
			map[string]any{"name": "app_user", "type": "string"},
			map[string]any{"name": "app_password", "type": "string"},
		}},
	}})
	if !isErr || !strings.Contains(text, "secret fields keep their type") {
		t.Fatalf("dropping the secret type = %v %s", isErr, text)
	}

	// The fixture's template has no extra vars: renaming it passes the
	// secret rules with nothing to check.
	var renamed struct {
		Template struct {
			Name string `json:"name"`
		} `json:"template"`
	}
	callOK(t, cs, "update_job_template", map[string]any{"template_id": f.template.String(), "fields": map[string]any{"name": "deploy-renamed"}}, &renamed)
	if renamed.Template.Name != "deploy-renamed" {
		t.Fatalf("renamed template = %+v", renamed.Template)
	}
}
