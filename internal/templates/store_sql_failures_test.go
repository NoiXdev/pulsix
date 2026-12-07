package templates_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/templates"
)

// TestSQLStoreTemplateCallsSurfaceFailures: the template rows' own reads
// and writes hand a database failure back behind their wrap text, and a
// failure in the middle of replacing the vault credentials leaves the old
// set (testdb.QueryFailer).
func TestSQLStoreTemplateCallsSurfaceFailures(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	q := gen.New(d.Pool())
	org := seedTemplatesOrg(t, q, "tpl-store-failures")
	scoped := db.WithOrgScope(ctx, org)
	store := templates.NewSQLStore(d)
	pb := seedEditorPlaybook(t, d, org)
	tpl, err := store.Create(scoped, templates.Template{ID: uuid.Must(uuid.NewV7()), OrgID: org, Name: "deploy", PlaybookID: pb, ExtraVars: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}

	dead, cancel := context.WithCancel(scoped)
	cancel()
	rev := tpl.Revision
	for _, c := range []struct {
		name, want string
		call       func() error
	}{
		{"Create", "create template: ", func() error {
			_, err := store.Create(dead, templates.Template{ID: uuid.Must(uuid.NewV7()), OrgID: org, Name: "x", PlaybookID: pb})
			return err
		}},
		{"Get", "get template: ", func() error { _, err := store.Get(dead, org, tpl.ID); return err }},
		{"List", "list templates: ", func() error { _, err := store.List(dead, org); return err }},
		{"Update", "update template: ", func() error { _, err := store.Update(dead, tpl, &rev); return err }},
		{"UpdateVariables", "update template variables: ", func() error { _, err := store.UpdateVariables(dead, tpl, &rev); return err }},
		{"Delete", "delete template: ", func() error { return store.Delete(dead, org, tpl.ID) }},
		{"ReplaceVaultCredentials", "begin replace template vault credentials: ", func() error {
			return store.ReplaceVaultCredentials(dead, org, tpl.ID, nil)
		}},
		{"ListVaultCredentials", "list template vault credentials: ", func() error {
			_, err := store.ListVaultCredentials(dead, org, tpl.ID)
			return err
		}},
		{"ListOrgVaultCredentials", "list org template vault credentials: ", func() error {
			_, err := store.ListOrgVaultCredentials(dead, org)
			return err
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := c.call(); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}

	for _, c := range []struct{ query, want string }{
		{"DeleteTemplateVaultCredentials", "delete template vault credentials: "},
		{"InsertTemplateVaultCredentials", "insert template vault credentials: "},
	} {
		t.Run("replace/"+c.query, func(t *testing.T) {
			failer.Fail(c.query, 1)
			defer failer.Reset()
			err := store.ReplaceVaultCredentials(scoped, org, tpl.ID, nil)
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}

	got, err := store.Get(scoped, org, tpl.ID)
	if err != nil || got.Name != "deploy" || got.Revision != tpl.Revision {
		t.Fatalf("template after the failures = %+v, %v", got, err)
	}
}

// TestSQLStoreRefusesStoredTemplatesItCannotRead: a row whose scope, extra
// vars or schema no longer decode is an error naming the column, on a
// single read and in the list, instead of a template with holes.
func TestSQLStoreRefusesStoredTemplatesItCannotRead(t *testing.T) {
	d := testdb.Open(t)
	q := gen.New(d.Pool())
	org := seedTemplatesOrg(t, q, "tpl-store-corrupt")
	scoped := db.WithOrgScope(ctx, org)
	store := templates.NewSQLStore(d)
	pb := seedEditorPlaybook(t, d, org)
	tpl, err := store.Create(scoped, templates.Template{ID: uuid.Must(uuid.NewV7()), OrgID: org, Name: "deploy", PlaybookID: pb})
	if err != nil {
		t.Fatal(err)
	}
	for column, want := range map[string]string{
		"scope":             "decode template scope: ",
		"extra_vars":        "decode template extra vars: ",
		"extra_vars_schema": "decode template extra vars schema: ",
	} {
		t.Run(column, func(t *testing.T) {
			if _, err := d.Pool().Exec(ctx, `UPDATE job_templates SET `+column+` = '[1]'::jsonb WHERE id = $1`, tpl.ID); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if _, err := d.Pool().Exec(ctx, `UPDATE job_templates SET scope = '{}'::jsonb, extra_vars = '{}'::jsonb, extra_vars_schema = NULL WHERE id = $1`, tpl.ID); err != nil {
					t.Fatal(err)
				}
			}()
			if _, err := store.Get(scoped, org, tpl.ID); err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Fatalf("Get = %v, want %q", err, want)
			}
			if _, err := store.List(scoped, org); err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Fatalf("List = %v, want %q", err, want)
			}
		})
	}
}

// TestVaultCredentialAsAnIdentity: a template's vault credential becomes a
// run's vault identity marked as the template's.
func TestVaultCredentialAsAnIdentity(t *testing.T) {
	id := uuid.New()
	got := templates.VaultCredential{CredentialID: id, Label: "prod"}.ToVaultIdentity()
	if got.CredentialID != id || got.Label != "prod" || !got.FromTemplate {
		t.Fatalf("identity = %+v", got)
	}
}
