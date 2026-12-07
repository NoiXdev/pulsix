package shared_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/shared"
)

// TestSQLStoreRefusesTemplateDefinitionsItCannotRead: a shared template
// whose stored extra vars or schema no longer decode fails the reads
// naming the column, instead of a definition with holes.
func TestSQLStoreRefusesTemplateDefinitionsItCannotRead(t *testing.T) {
	d := testdb.Open(t)
	store := shared.NewSQLStore(d)
	repo := seedSharedRepoDef(t, d, "corrupt-repo")
	def, err := store.CreateTemplateWithProjections(ctx, shared.TemplateDefinition{ID: uuid.Must(uuid.NewV7()), Name: "deploy", SharedRepoID: repo.ID, PlaybookPath: "site.yml"})
	if err != nil {
		t.Fatal(err)
	}
	for column, want := range map[string]string{
		"extra_vars":        "decode template extra vars: ",
		"extra_vars_schema": "decode template extra vars schema: ",
	} {
		t.Run(column, func(t *testing.T) {
			if _, err := d.Pool().Exec(ctx, `UPDATE shared_job_templates SET `+column+` = '"x"'::jsonb WHERE id = $1`, def.ID); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if _, err := d.Pool().Exec(ctx, `UPDATE shared_job_templates SET extra_vars = '{}'::jsonb, extra_vars_schema = NULL WHERE id = $1`, def.ID); err != nil {
					t.Fatal(err)
				}
			}()
			if _, err := store.GetTemplateDefinition(ctx, def.ID); err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Errorf("GetTemplateDefinition = %v, want %q", err, want)
			}
			if _, err := store.ListTemplateDefinitions(ctx); err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Errorf("ListTemplateDefinitions = %v, want %q", err, want)
			}
		})
	}
}
