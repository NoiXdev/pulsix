package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/api/apitest"
	"github.com/noixdev/pulsix/internal/db"
)

type orgRefBody struct {
	ID   string `json:"id"`
	Slug string `json:"slug"`
	Name string `json:"name"`
}

type sharePreviewBody struct {
	Preview struct {
		Name        string       `json:"name"`
		URL         string       `json:"url"`
		Projections int          `json:"projections"`
		NameTakenBy []orgRefBody `json:"name_taken_by"`
		SameURL     []orgRefBody `json:"same_url"`
	} `json:"preview"`
}

type unsharePreviewBody struct {
	Preview struct {
		Definition struct {
			ID          string `json:"id"`
			OriginOrgID string `json:"origin_org_id"`
		} `json:"definition"`
		Templates     []string `json:"templates"`
		Organizations []struct {
			Org        orgRefBody `json:"org"`
			Origin     bool       `json:"origin"`
			Configured bool       `json:"configured"`
			Uses       []string   `json:"uses"`
		} `json:"organizations"`
	} `json:"preview"`
}

// seedRepoIn inserts an organization's own repository directly.
func seedRepoIn(t *testing.T, s *apitest.Server, orgID uuid.UUID, name, url string) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	if _, err := s.DB.Exec(db.WithOrgScope(context.Background(), orgID),
		`INSERT INTO git_repos (id, org_id, name, url, branch, subpath) VALUES ($1, $2, $3, $4, 'main', '')`, id, orgID, name, url); err != nil {
		t.Fatal(err)
	}
	return id
}

func countAudit(t *testing.T, s *apitest.Server, action string, orgID uuid.UUID, object string) (int, string) {
	t.Helper()
	var (
		n     int
		trail string
	)
	if err := s.DB.Pool().QueryRow(t.Context(),
		`SELECT count(*), coalesce(string_agg(summary || ' ' || meta::text, ' '), '')
		   FROM audit_events WHERE action = $1 AND org_id = $2 AND object_type = 'shared_repo' AND object_id = $3`,
		action, orgID, object).Scan(&n, &trail); err != nil {
		t.Fatal(err)
	}
	return n, trail
}

func TestShareAndUnshareThroughTheAPI(t *testing.T) {
	s := apitest.New(t)
	admin := s.SeedUser("convert-admin@example.test", "correct horse battery")
	makeInstanceAdmin(t, s, admin)
	ac := s.LoginAs(admin)
	owner := s.SeedUser("convert-owner@example.test", "correct horse battery")
	origin := s.SeedOrg("convert-origin", owner)
	twin := s.SeedOrg("convert-twin", owner)
	user := s.SeedOrg("convert-user", owner)
	repoID := seedRepoIn(t, s, origin, "infra", "https://git.example.com/acme/infra.git")
	seedRepoIn(t, s, twin, "infra-copy", "git@git.example.com:acme/infra")
	base := s.HTTP.URL + "/api/v1/admin/repos/definitions"

	resp := requestJSON(t, ac, http.MethodGet, base+"/share-preview?org_id="+origin.String()+"&repo_id="+repoID.String(), nil)
	var sp sharePreviewBody
	decodeInto(t, resp, &sp)
	if sp.Preview.Name != "infra" || sp.Preview.Projections != 2 || len(sp.Preview.NameTakenBy) != 0 ||
		len(sp.Preview.SameURL) != 1 || sp.Preview.SameURL[0].Slug != "convert-twin" {
		t.Fatalf("share preview = %+v", sp.Preview)
	}

	resp = postJSON(t, ac, base+"/share", map[string]any{"org_id": origin.String(), "repo_id": repoID.String()})
	body := mustReadBody(t, resp)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("share: %d %s", resp.StatusCode, body)
	}
	var created repoDefinitionDetailBody
	if err := json.Unmarshal([]byte(body), &created); err != nil {
		t.Fatal(err)
	}
	defID := created.Definition.ID
	if n, trail := countAudit(t, s, "POST shareOrgRepo", origin, defID); n != 1 || !strings.Contains(trail, repoID.String()) || !strings.Contains(trail, "infra") {
		t.Fatalf("share audit = %d %q, want one event in the origin org naming the repository", n, trail)
	}

	// A second share of the same row is a conflict.
	resp = postJSON(t, ac, base+"/share", map[string]any{"org_id": origin.String(), "repo_id": repoID.String()})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("second share: %d %s, want 409", resp.StatusCode, mustReadBody(t, resp))
	}

	// The user organization registers a playbook on its projection.
	var userProj uuid.UUID
	if err := s.DB.Pool().QueryRow(t.Context(), `SELECT id FROM git_repos WHERE org_id = $1 AND shared_repo_id = $2`, user, defID).Scan(&userProj); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(db.WithOrgScope(context.Background(), user),
		`INSERT INTO playbooks (id, org_id, repo_id, path, source) VALUES ($1, $2, $3, 'site.yml', 'repo')`, uuid.Must(uuid.NewV7()), user, userProj); err != nil {
		t.Fatal(err)
	}

	resp = requestJSON(t, ac, http.MethodGet, base+"/"+defID+"/unshare-preview", nil)
	var up unsharePreviewBody
	decodeInto(t, resp, &up)
	if up.Preview.Definition.OriginOrgID != origin.String() || len(up.Preview.Organizations) != 3 {
		t.Fatalf("unshare preview = %+v", up.Preview)
	}
	for _, o := range up.Preview.Organizations {
		wantUses := o.Org.Slug == "convert-user"
		if (len(o.Uses) > 0) != wantUses || o.Origin != (o.Org.Slug == "convert-origin") {
			t.Fatalf("preview org %+v", o)
		}
	}

	resp = postJSON(t, ac, base+"/"+defID+"/unshare", map[string]any{"org_id": origin.String()})
	body = mustReadBody(t, resp)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(body, "convert-user") || !strings.Contains(body, "playbook") {
		t.Fatalf("unshare while used: %d %s, want 409 naming convert-user and its playbook", resp.StatusCode, body)
	}

	// Picking the organization that uses it is allowed: the others go.
	resp = postJSON(t, ac, base+"/"+defID+"/unshare", map[string]any{"org_id": user.String()})
	body = mustReadBody(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, userProj.String()) {
		t.Fatalf("unshare to user: %d %s", resp.StatusCode, body)
	}
	if n, trail := countAudit(t, s, "POST unshareRepoDefinition", user, defID); n != 1 || !strings.Contains(trail, userProj.String()) {
		t.Fatalf("unshare audit = %d %q", n, trail)
	}
	// Every organization that lost its copy sees it in its own activity
	// log, naming the repository and nobody else (fix round 1, finding 4).
	for _, lost := range []uuid.UUID{origin, twin} {
		n, trail := countAudit(t, s, "POST unshareRepoDefinition", lost, defID)
		if n != 1 || !strings.Contains(trail, "infra") || !strings.Contains(trail, "instance administrator") ||
			strings.Contains(trail, "convert-") || strings.Contains(trail, user.String()) {
			t.Fatalf("removal audit in %s = %d %q, want one event naming only the repository", lost, n, trail)
		}
	}
	var left int
	if err := s.DB.Pool().QueryRow(t.Context(), `SELECT count(*) FROM git_repos WHERE id = $1`, repoID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("origin's projection left = %d (%v), want removed", left, err)
	}
}

func TestShareRefusalsThroughTheAPI(t *testing.T) {
	s := apitest.New(t)
	admin := s.SeedUser("convert-refuse-admin@example.test", "correct horse battery")
	makeInstanceAdmin(t, s, admin)
	ac := s.LoginAs(admin)
	owner := s.SeedUser("convert-refuse-owner@example.test", "correct horse battery")
	origin := s.SeedOrg("refuse-origin", owner)
	clash := s.SeedOrg("refuse-clash", owner)
	repoID := seedRepoIn(t, s, origin, "infra", "https://git.example.com/acme/infra.git")
	seedRepoIn(t, s, clash, "infra", "https://git.example.com/clash/infra.git")
	tokenRepo := seedRepoIn(t, s, origin, "tokened", "https://ghp_secret@git.example.com/acme/t.git")
	base := s.HTTP.URL + "/api/v1/admin/repos/definitions"

	resp := requestJSON(t, ac, http.MethodGet, base+"/share-preview?org_id="+origin.String()+"&repo_id="+repoID.String(), nil)
	var sp sharePreviewBody
	decodeInto(t, resp, &sp)
	if len(sp.Preview.NameTakenBy) != 1 || sp.Preview.NameTakenBy[0].Slug != "refuse-clash" {
		t.Fatalf("preview name_taken_by = %+v", sp.Preview.NameTakenBy)
	}
	resp = postJSON(t, ac, base+"/share", map[string]any{"org_id": origin.String(), "repo_id": repoID.String()})
	body := mustReadBody(t, resp)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(body, "refuse-clash") {
		t.Fatalf("share with a name clash: %d %s", resp.StatusCode, body)
	}
	resp = postJSON(t, ac, base+"/share", map[string]any{"org_id": origin.String(), "repo_id": tokenRepo.String()})
	body = mustReadBody(t, resp)
	if resp.StatusCode != http.StatusBadRequest || strings.Contains(body, "ghp_secret") {
		t.Fatalf("share with a token in the URL: %d %s, want 400 without the token", resp.StatusCode, body)
	}
	resp = postJSON(t, ac, base+"/share", map[string]any{"org_id": clash.String(), "repo_id": repoID.String()})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("share of another org's repo id: %d, want 404", resp.StatusCode)
	}
}

func TestRepoConversionRoutesRequireInstanceAdmin(t *testing.T) {
	s := apitest.New(t)
	member := s.SeedUser("convert-gate-member@example.test", "correct horse battery")
	org := s.SeedOrg("convert-gate-org", member)
	repoID := seedRepoIn(t, s, org, "mine", "https://git.example.com/mine.git")
	c := s.LoginAs(member)
	base := s.HTTP.URL + "/api/v1/admin/repos/definitions"
	someID := "00000000-0000-0000-0000-000000000000"
	cases := []struct {
		name, method, url string
		body              any
	}{
		{"share preview", http.MethodGet, base + "/share-preview?org_id=" + org.String() + "&repo_id=" + repoID.String(), nil},
		{"share", http.MethodPost, base + "/share", map[string]any{"org_id": org.String(), "repo_id": repoID.String()}},
		{"unshare preview", http.MethodGet, base + "/" + someID + "/unshare-preview", nil},
		{"unshare", http.MethodPost, base + "/" + someID + "/unshare", map[string]any{"org_id": org.String()}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := requestJSON(t, c, tc.method, tc.url, tc.body)
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("%s as non-admin: %d, want 403; %s", tc.name, resp.StatusCode, mustReadBody(t, resp))
			}
		})
	}
	var shared *uuid.UUID
	if err := s.DB.Pool().QueryRow(t.Context(), `SELECT shared_repo_id FROM git_repos WHERE id = $1`, repoID).Scan(&shared); err != nil || shared != nil {
		t.Fatalf("repository changed by a refused call: %v %v", shared, err)
	}
}
