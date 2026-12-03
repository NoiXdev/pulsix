package templates_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/playbooks"
	"github.com/noixdev/pulsix/internal/templates"
)

// TestTemplatesOfARepositoryAndAPlaybook: the indexes a sync and a
// playbook edit use find the templates on that repository or playbook,
// and the automatic lists only those that follow their source.
func TestTemplatesOfARepositoryAndAPlaybook(t *testing.T) {
	d := testdb.Open(t)
	org := seedTemplatesOrg(t, gen.New(d.Pool()), "tmpl-indexes")
	scoped := db.WithOrgScope(ctx, org)
	store := templates.NewSQLStore(d)
	repoID := seedTemplatesRepo(t, d, org, "infra")
	repoPb, err := playbooks.NewSQLStore(d).Create(scoped, playbooks.Playbook{
		ID: uuid.Must(uuid.NewV7()), OrgID: org, Source: playbooks.SourceRepo, RepoID: &repoID, Path: ptr("site.yml"),
	})
	if err != nil {
		t.Fatal(err)
	}
	editorPb := seedEditorPlaybook(t, d, org)
	create := func(name string, playbookID uuid.UUID) templates.Template {
		t.Helper()
		tpl, err := store.Create(scoped, templates.Template{ID: uuid.Must(uuid.NewV7()), OrgID: org, PlaybookID: playbookID, Name: name, ExtraVars: map[string]any{}})
		if err != nil {
			t.Fatal(err)
		}
		return tpl
	}
	auto, manual, editor := create("auto", repoPb.ID), create("manual", repoPb.ID), create("editor", editorPb)
	auto.VarsMode = templates.ModeAutomatic
	if _, err := store.SetVarsLink(scoped, auto); err != nil {
		t.Fatal(err)
	}

	sorted := func(ids ...uuid.UUID) []uuid.UUID {
		slices.SortFunc(ids, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
		return ids
	}
	ofRepo, err := store.IDsOfRepo(scoped, org, repoID)
	if err != nil || !slices.Equal(sorted(ofRepo...), sorted(auto.ID, manual.ID)) {
		t.Fatalf("IDsOfRepo = %v, %v; want auto and manual", ofRepo, err)
	}
	ofPlaybook, err := store.IDsOfPlaybook(scoped, org, editorPb)
	if err != nil || !slices.Equal(ofPlaybook, []uuid.UUID{editor.ID}) {
		t.Fatalf("IDsOfPlaybook = %v, %v; want editor", ofPlaybook, err)
	}
	automatic, err := store.ListAutomaticForPlaybook(scoped, org, repoPb.ID)
	if err != nil || len(automatic) != 1 || automatic[0].ID != auto.ID || automatic[0].VarsMode != templates.ModeAutomatic {
		t.Fatalf("ListAutomaticForPlaybook = %+v, %v; want auto", automatic, err)
	}
	if none, err := store.ListAutomaticForPlaybook(scoped, org, editorPb); err != nil || len(none) != 0 {
		t.Fatalf("ListAutomaticForPlaybook(editor) = %+v, %v; want none", none, err)
	}
	if reaching, err := store.IDsReaching(scoped, org, nil); err != nil || reaching != nil {
		t.Fatalf("IDsReaching(nothing) = %v, %v; want nothing, without a query", reaching, err)
	}
}

// TestTemplateStoreReadsSurfaceFailures: the store's indexes, the
// follow-up reads and writes hand a database failure back, named.
func TestTemplateStoreReadsSurfaceFailures(t *testing.T) {
	store := templates.NewSQLStore(testdb.Open(t))
	dead, cancel := context.WithCancel(ctx)
	cancel()
	org, id := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	tests := []struct {
		name, wantMsg string
		call          func() error
	}{
		{"ListAutomaticForRepo", "list automatic templates of a repository: ", func() error { _, err := store.ListAutomaticForRepo(dead, org, id); return err }},
		{"IDsOfRepo", "list the templates of a repository: ", func() error { _, err := store.IDsOfRepo(dead, org, id); return err }},
		{"IDsReaching", "list the templates reaching others through follow-ups: ", func() error {
			_, err := store.IDsReaching(dead, org, []uuid.UUID{id})
			return err
		}},
		{"IDsOfPlaybook", "list the templates of a playbook: ", func() error { _, err := store.IDsOfPlaybook(dead, org, id); return err }},
		{"ListAutomaticForPlaybook", "list automatic templates of a playbook: ", func() error {
			_, err := store.ListAutomaticForPlaybook(dead, org, id)
			return err
		}},
		{"LockFollowUpGraph", "acquire follow-up graph lock: ", func() error { return store.LockFollowUpGraph(dead, org) }},
		{"ReplaceFollowUps", "begin replace template follow-ups: ", func() error { return store.ReplaceFollowUps(dead, org, id, nil) }},
		{"ListFollowUps", "list template follow-ups: ", func() error { _, err := store.ListFollowUps(dead, org, id); return err }},
		{"ListOrgFollowUps", "list org template follow-ups: ", func() error { _, err := store.ListOrgFollowUps(dead, org); return err }},
		{"FollowUpReferrers", "list follow-up referrers: ", func() error { _, err := store.FollowUpReferrers(dead, org, id); return err }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.call(); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tc.wantMsg) {
				t.Fatalf("err = %v; want %q… wrapping context.Canceled", err, tc.wantMsg)
			}
		})
	}
}

// TestReplaceFollowUpsRefusesAnUnknownTemplate: a follow-up naming a
// template that does not exist is not found, and the template keeps the
// follow-ups it had.
func TestReplaceFollowUpsRefusesAnUnknownTemplate(t *testing.T) {
	d := testdb.Open(t)
	org := seedTemplatesOrg(t, gen.New(d.Pool()), "tmpl-follow-up-unknown")
	scoped := db.WithOrgScope(ctx, org)
	store := templates.NewSQLStore(d)
	pb := seedEditorPlaybook(t, d, org)
	mk := func(name string) uuid.UUID {
		tpl, err := store.Create(scoped, templates.Template{ID: uuid.Must(uuid.NewV7()), OrgID: org, PlaybookID: pb, Name: name, ExtraVars: map[string]any{}})
		if err != nil {
			t.Fatal(err)
		}
		return tpl.ID
	}
	root, next := mk("root"), mk("next")
	if err := store.ReplaceFollowUps(scoped, org, root, []uuid.UUID{next}); err != nil {
		t.Fatal(err)
	}
	if err := store.ReplaceFollowUps(scoped, org, root, []uuid.UUID{uuid.Must(uuid.NewV7())}); !errors.Is(err, templates.ErrNotFound) {
		t.Fatalf("ReplaceFollowUps(unknown) = %v; want ErrNotFound", err)
	}
	got, err := store.ListFollowUps(scoped, org, root)
	if err != nil || len(got) != 1 || got[0].TemplateID != next {
		t.Fatalf("follow-ups after the refusal = %+v, %v; want next kept", got, err)
	}
}
