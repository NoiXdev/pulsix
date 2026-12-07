package shared_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/shared"
)

// TestDefinitionWritesNameAFailingNameCheck: every create and update of a
// repository, template or check definition checks the organizations'
// names first; when that read fails the write is refused behind the
// check's text and nothing is written.
func TestDefinitionWritesNameAFailingNameCheck(t *testing.T) {
	errDown := errors.New("store down")
	id := uuid.Must(uuid.NewV7())
	repo := shared.RepoDefinitionInput{Name: "infra", URL: "https://git.example.com/infra.git"}
	tmpl := shared.TemplateDefinitionInput{Name: "deploy-site", SharedRepoID: uuid.Must(uuid.NewV7()), PlaybookPath: "site.yml"}
	check := shared.CheckDefinitionInput{Key: "disk-data", Plugin: "disk", Interval: 300 * time.Second}
	for _, c := range []struct {
		name, want string
		arm        func(*fakeStore)
		call       func(*shared.Service) error
	}{
		{"create repo", "list existing repo names: ", func(f *fakeStore) { f.forceExistingNamesErr = errDown }, func(s *shared.Service) error {
			_, err := s.CreateRepo(ctx, repo)
			return err
		}},
		{"update repo", "list existing repo names: ", func(f *fakeStore) { f.forceExistingNamesErr = errDown }, func(s *shared.Service) error {
			_, err := s.UpdateRepo(ctx, id, repo)
			return err
		}},
		{"create template", "list existing template names: ", func(f *fakeStore) { f.forceExistingTemplatesErr = errDown }, func(s *shared.Service) error {
			_, err := s.CreateTemplate(ctx, tmpl)
			return err
		}},
		{"update template", "list existing template names: ", func(f *fakeStore) { f.forceExistingTemplatesErr = errDown }, func(s *shared.Service) error {
			_, err := s.UpdateTemplate(ctx, id, tmpl)
			return err
		}},
		{"create check", "list existing check definition keys: ", func(f *fakeStore) { f.forceExistingCheckDefsErr = errDown }, func(s *shared.Service) error {
			_, err := s.CreateCheckDefinition(ctx, check)
			return err
		}},
		{"update check", "list existing check definition keys: ", func(f *fakeStore) { f.forceExistingCheckDefsErr = errDown }, func(s *shared.Service) error {
			_, err := s.UpdateCheckDefinition(ctx, id, check)
			return err
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			store := newFakeStore()
			store.defs[id] = shared.RepoDefinition{ID: id, Name: "infra", URL: "https://git.example.com/infra.git", Branch: "main"}
			c.arm(store)
			err := c.call(shared.NewService(store))
			if !errors.Is(err, errDown) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want the store's error behind %q", err, c.want)
			}
			if len(store.createCalls)+len(store.updateCalls)+len(store.createTemplateCalls)+len(store.updateTemplateCalls)+len(store.createCheckDefCalls)+len(store.updateCheckDefCalls) != 0 {
				t.Fatal("a write went through")
			}
		})
	}
}
