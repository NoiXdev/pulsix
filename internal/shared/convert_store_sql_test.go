package shared_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/shared"
)

// seedOwnRepo inserts an organization's own repository with a credential
// bound, the raw material of "Make shared".
func seedOwnRepo(t *testing.T, d *db.DB, orgID uuid.UUID, name, url string) (repoID, credID uuid.UUID) {
	t.Helper()
	repoID, credID = uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	if _, err := d.Exec(db.WithOrgScope(ctx, orgID),
		`INSERT INTO credentials (id, org_id, name, kind, secret) VALUES ($1, $2, $3, 'git_key', $4)`,
		credID, orgID, "deploy-"+name, []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(db.WithOrgScope(ctx, orgID),
		`INSERT INTO git_repos (id, org_id, name, url, branch, subpath, credential_id) VALUES ($1, $2, $3, $4, 'main', 'ansible', $5)`,
		repoID, orgID, name, url, credID); err != nil {
		t.Fatal(err)
	}
	return repoID, credID
}

// seedTemplateRunAndTrigger gives orgID a template on playbookID, one run
// of it and a template_run trigger on it — the has_run and template-trigger
// branches of the usage check.
func seedTemplateRunAndTrigger(t *testing.T, d *db.DB, orgID, playbookID uuid.UUID) {
	t.Helper()
	scoped := db.WithOrgScope(ctx, orgID)
	tplID, zoneID := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	stmts := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO job_templates (id, org_id, name, playbook_id, scope) VALUES ($1, $2, 'deploy', $3, '{}')`, []any{tplID, orgID, playbookID}},
		{`INSERT INTO zones (id, org_id, slug, name) VALUES ($1, $2, 'default', 'Default')`, []any{zoneID, orgID}},
		{`INSERT INTO jobs (id, org_id, zone_id, kind, template_id, run_group_id, status) VALUES ($1, $2, $3, 'run', $4, $1, 'succeeded')`,
			[]any{uuid.Must(uuid.NewV7()), orgID, zoneID, tplID}},
		{`INSERT INTO job_triggers (id, org_id, kind, template_id, name, preset, auth, signature_header, secret, rate_limit)
		  VALUES ($1, $2, 'template_run', $3, 'deploy-hook', 'pulsix', 'hmac', 'X-Signature', $4, '{}'::jsonb)`,
			[]any{uuid.Must(uuid.NewV7()), orgID, tplID, []byte("secret")}},
	}
	for _, st := range stmts {
		if _, err := d.Exec(scoped, st.sql, st.args...); err != nil {
			t.Fatal(err)
		}
	}
}

func seedTemplateAndSchedule(t *testing.T, d *db.DB, orgID, playbookID uuid.UUID) {
	t.Helper()
	tplID := uuid.Must(uuid.NewV7())
	if _, err := d.Exec(db.WithOrgScope(ctx, orgID),
		`INSERT INTO job_templates (id, org_id, name, playbook_id, scope) VALUES ($1, $2, 'deploy', $3, '{}')`,
		tplID, orgID, playbookID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(db.WithOrgScope(ctx, orgID),
		`INSERT INTO schedules (id, org_id, template_id, name, mode, cron, timezone, guards) VALUES ($1, $2, $3, 'nightly', 'cron', '0 3 * * *', 'UTC', '{}')`,
		uuid.Must(uuid.NewV7()), orgID, tplID); err != nil {
		t.Fatal(err)
	}
}

func repoRow(t *testing.T, d *db.DB, id uuid.UUID) (sharedID *uuid.UUID, credID *uuid.UUID) {
	t.Helper()
	var s, c *uuid.UUID
	if err := d.Pool().QueryRow(ctx, `SELECT shared_repo_id, credential_id FROM git_repos WHERE id = $1`, id).Scan(&s, &c); err != nil {
		t.Fatalf("read repo %s: %v", id, err)
	}
	return s, c
}

func newConverter(d *db.DB) *shared.Converter {
	return shared.NewConverter(shared.NewSQLStore(d), nil)
}

func TestShareKeepsTheRowAndItsBindings(t *testing.T) {
	d := testdb.Open(t)
	q := gen.New(d.Pool())
	origin := seedOrg(t, q, "origin")
	other := seedOrg(t, q, "other")
	repoID, credID := seedOwnRepo(t, d, origin, "infra", "https://git.example.com/acme/infra.git")
	pb := seedPlaybook(t, d, origin, repoID)
	seedTemplateAndSchedule(t, d, origin, pb)
	trig := seedJobTrigger(t, d, origin, repoID)
	seedVaultCredentialBinding(t, d, origin, repoID)

	def, err := newConverter(d).Share(ctx, origin, repoID)
	if err != nil {
		t.Fatal(err)
	}
	if def.Name != "infra" || def.URL != "https://git.example.com/acme/infra.git" || def.Branch != "main" || def.Subpath != "ansible" {
		t.Fatalf("definition = %+v, want the row's name, url, branch and subpath", def)
	}
	if def.OriginOrgID == nil || *def.OriginOrgID != origin {
		t.Fatalf("origin = %v, want %s", def.OriginOrgID, origin)
	}
	sharedID, cred := repoRow(t, d, repoID)
	if sharedID == nil || *sharedID != def.ID {
		t.Fatalf("origin row shared_repo_id = %v, want %s (same row, now a projection)", sharedID, def.ID)
	}
	if cred == nil || *cred != credID {
		t.Fatalf("origin row credential = %v, want it kept (%s)", cred, credID)
	}
	if n := countVaultCredentialBindings(t, d, repoID); n != 1 {
		t.Fatalf("vault bindings = %d, want 1 kept", n)
	}
	var triggers int
	if err := d.Pool().QueryRow(ctx, `SELECT count(*) FROM job_triggers WHERE id = $1 AND repo_id = $2`, trig, repoID).Scan(&triggers); err != nil || triggers != 1 {
		t.Fatalf("trigger kept = %d (%v), want 1", triggers, err)
	}
	if !projectionExists(t, d, other, def.ID) {
		t.Fatal("other organization got no projection")
	}
	if n := countProjections(t, d, def.ID); n != 2 {
		t.Fatalf("projections = %d, want 2 (origin row + other)", n)
	}
	got, err := shared.NewService(shared.NewSQLStore(d)).GetRepo(ctx, def.ID)
	if err != nil || got.OriginOrgID == nil || *got.OriginOrgID != origin {
		t.Fatalf("GetRepo origin = %+v, %v", got, err)
	}
}

func TestShareProjectsIntoOtherOrgsAndLeavesSameURLRepos(t *testing.T) {
	d := testdb.Open(t)
	q := gen.New(d.Pool())
	origin := seedOrg(t, q, "origin")
	twin := seedOrg(t, q, "twin")
	plain := seedOrg(t, q, "plain")
	repoID, _ := seedOwnRepo(t, d, origin, "infra", "https://git.example.com/acme/infra.git")
	twinRepo, twinCred := seedOwnRepo(t, d, twin, "infra-copy", "git@git.example.com:acme/infra")

	c := newConverter(d)
	p, err := c.PreviewShare(ctx, origin, repoID)
	if err != nil {
		t.Fatal(err)
	}
	if p.Projections != 2 || len(p.NameTakenBy) != 0 || !slices.Equal(p.SameURL, []uuid.UUID{twin}) {
		t.Fatalf("preview = %+v, want 2 projections, no name clash, same URL in twin only", p)
	}
	if s, _ := repoRow(t, d, repoID); s != nil {
		t.Fatal("preview wrote the origin row")
	}

	def, err := c.Share(ctx, origin, repoID)
	if err != nil {
		t.Fatal(err)
	}
	for _, org := range []uuid.UUID{twin, plain} {
		id, name, url, branch, subpath := projectionRow(t, d, org, def.ID)
		if name != "infra" || url != def.URL || branch != "main" || subpath != "ansible" {
			t.Fatalf("projection in %s = %s %s %s %s", org, name, url, branch, subpath)
		}
		if _, cred := repoRow(t, d, id); cred != nil {
			t.Fatalf("projection in %s carries credential %s, want none", org, cred)
		}
	}
	s, cred := repoRow(t, d, twinRepo)
	if s != nil || cred == nil || *cred != twinCred {
		t.Fatalf("twin's own repository changed: shared=%v cred=%v", s, cred)
	}
}

func TestShareRefusesANameTakenElsewhere(t *testing.T) {
	d := testdb.Open(t)
	q := gen.New(d.Pool())
	origin := seedOrg(t, q, "origin")
	clash := seedOrg(t, q, "clash")
	repoID, _ := seedOwnRepo(t, d, origin, "infra", "https://git.example.com/acme/infra.git")
	seedOwnRepo(t, d, clash, "infra", "https://git.example.com/clash/other.git")

	_, err := newConverter(d).Share(ctx, origin, repoID)
	var coll *shared.NameCollisionError
	if !errors.As(err, &coll) || !slices.Equal(coll.Orgs, []uuid.UUID{clash}) {
		t.Fatalf("err = %v, want a name collision naming clash", err)
	}
	if s, _ := repoRow(t, d, repoID); s != nil {
		t.Fatal("refused share still linked the row")
	}
	var defs int
	if err := d.Pool().QueryRow(ctx, `SELECT count(*) FROM shared_repos`).Scan(&defs); err != nil || defs != 0 {
		t.Fatalf("definitions after refusal = %d (%v), want 0", defs, err)
	}
}

func TestShareRefusesAProjectionAndAnUnknownRepo(t *testing.T) {
	d := testdb.Open(t)
	q := gen.New(d.Pool())
	origin := seedOrg(t, q, "origin")
	repoID, _ := seedOwnRepo(t, d, origin, "infra", "https://git.example.com/acme/infra.git")
	c := newConverter(d)
	if _, err := c.Share(ctx, origin, repoID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Share(ctx, origin, repoID); !errors.Is(err, shared.ErrAlreadyShared) {
		t.Fatalf("second share err = %v, want ErrAlreadyShared", err)
	}
	if _, err := c.Share(ctx, origin, uuid.Must(uuid.NewV7())); !errors.Is(err, shared.ErrNotFound) {
		t.Fatalf("unknown repo err = %v, want ErrNotFound", err)
	}
	other := seedOrg(t, q, "other")
	if _, err := c.Share(ctx, other, repoID); !errors.Is(err, shared.ErrNotFound) {
		t.Fatalf("repo of another org err = %v, want ErrNotFound", err)
	}
}

func TestUnshareRefusedWhileAnotherOrgUsesIt(t *testing.T) {
	d := testdb.Open(t)
	q := gen.New(d.Pool())
	origin := seedOrg(t, q, "origin")
	user := seedOrg(t, q, "user")
	hooked := seedOrg(t, q, "hooked")
	runner := seedOrg(t, q, "runner")
	registered := seedOrg(t, q, "registered")
	idle := seedOrg(t, q, "idle")
	repoID, _ := seedOwnRepo(t, d, origin, "infra", "https://git.example.com/acme/infra.git")
	c := newConverter(d)
	def, err := c.Share(ctx, origin, repoID)
	if err != nil {
		t.Fatal(err)
	}
	userProj, _, _, _, _ := projectionRow(t, d, user, def.ID)
	seedTemplateAndSchedule(t, d, user, seedPlaybook(t, d, user, userProj))
	hookedProj, _, _, _, _ := projectionRow(t, d, hooked, def.ID)
	seedJobTrigger(t, d, hooked, hookedProj)
	runnerProj, _, _, _, _ := projectionRow(t, d, runner, def.ID)
	seedTemplateRunAndTrigger(t, d, runner, seedPlaybook(t, d, runner, runnerProj))
	registeredProj, _, _, _, _ := projectionRow(t, d, registered, def.ID)
	seedPlaybook(t, d, registered, registeredProj)
	idleProj, _, _, _, _ := projectionRow(t, d, idle, def.ID)
	idleCred := uuid.Must(uuid.NewV7())
	if _, err := d.Exec(db.WithOrgScope(ctx, idle),
		`INSERT INTO credentials (id, org_id, name, kind, secret) VALUES ($1, $2, 'deploy', 'git_key', $3)`, idleCred, idle, []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(db.WithOrgScope(ctx, idle), `UPDATE git_repos SET credential_id = $1 WHERE id = $2`, idleCred, idleProj); err != nil {
		t.Fatal(err)
	}

	p, err := c.PreviewUnshare(ctx, def.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range p.Usage {
		if u.OrgID == idle && (!u.Configured || u.Used()) {
			t.Fatalf("idle usage = %+v, want configured (credential_id) and unused", u)
		}
	}

	_, err = c.Unshare(ctx, def.ID, origin)
	var used *shared.UsedElsewhereError
	if !errors.As(err, &used) || !errors.Is(err, shared.ErrInUse) {
		t.Fatalf("err = %v, want UsedElsewhereError", err)
	}
	got := map[uuid.UUID][]string{}
	for _, u := range used.Orgs {
		got[u.OrgID] = u.Reasons()
	}
	want := map[uuid.UUID][]string{
		user:       {shared.UsageJobTemplate, shared.UsageSchedule},
		hooked:     {shared.UsageJobTrigger},
		runner:     {shared.UsageJobTemplate, shared.UsageRun, shared.UsageJobTrigger},
		registered: {shared.UsagePlaybook},
	}
	if len(got) != len(want) {
		t.Fatalf("blockers = %v, want %v", got, want)
	}
	for org, reasons := range want {
		if !slices.Equal(got[org], reasons) {
			t.Fatalf("blockers = %v, want %v", got, want)
		}
	}
	if n := countProjections(t, d, def.ID); n != 6 {
		t.Fatalf("projections after refusal = %d, want 6 untouched", n)
	}
}

func TestUnshareRemovesUnusedProjections(t *testing.T) {
	d := testdb.Open(t)
	q := gen.New(d.Pool())
	origin := seedOrg(t, q, "origin")
	idle := seedOrg(t, q, "idle")
	repoID, credID := seedOwnRepo(t, d, origin, "infra", "https://git.example.com/acme/infra.git")
	pb := seedPlaybook(t, d, origin, repoID)
	seedTemplateAndSchedule(t, d, origin, pb)
	c := newConverter(d)
	def, err := c.Share(ctx, origin, repoID)
	if err != nil {
		t.Fatal(err)
	}
	idleProj, _, _, _, _ := projectionRow(t, d, idle, def.ID)
	seedVaultCredentialBinding(t, d, idle, idleProj) // configured, not used

	p, err := c.PreviewUnshare(ctx, def.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Usage) != 2 || len(shared.UsageBlockers(p.Usage, origin)) != 0 {
		t.Fatalf("preview usage = %+v, want two projections and no blocker for origin", p.Usage)
	}
	if b := shared.UsageBlockers(p.Usage, idle); len(b) != 1 || b[0].OrgID != origin {
		t.Fatalf("blockers for idle = %+v, want origin", b)
	}

	res, err := c.Unshare(ctx, def.ID, origin)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.RepoID; got != repoID || res.Definition.ID != def.ID {
		t.Fatalf("unshare returned %s, want the origin row %s", got, repoID)
	}
	s, cred := repoRow(t, d, repoID)
	if s != nil || cred == nil || *cred != credID {
		t.Fatalf("origin row after unshare: shared=%v cred=%v, want ordinary with its credential", s, cred)
	}
	if projectionExists(t, d, idle, def.ID) || countVaultCredentialBindings(t, d, idleProj) != 0 {
		t.Fatal("idle projection or its vault binding survived")
	}
	var defs int
	if err := d.Pool().QueryRow(ctx, `SELECT count(*) FROM shared_repos WHERE id = $1`, def.ID).Scan(&defs); err != nil || defs != 0 {
		t.Fatalf("definition left = %d (%v)", defs, err)
	}
	var playbooks int
	if err := d.Pool().QueryRow(ctx, `SELECT count(*) FROM playbooks WHERE repo_id = $1`, repoID).Scan(&playbooks); err != nil || playbooks != 1 {
		t.Fatalf("origin playbooks = %d (%v), want 1", playbooks, err)
	}
}

func TestUnshareToAnOrgWithoutOriginAndUnknownTargets(t *testing.T) {
	d := testdb.Open(t)
	q := gen.New(d.Pool())
	a := seedOrg(t, q, "a")
	b := seedOrg(t, q, "b")
	def, err := shared.NewService(shared.NewSQLStore(d)).CreateRepo(ctx, shared.RepoDefinitionInput{Name: "base", URL: "https://git.example.com/base.git"})
	if err != nil {
		t.Fatal(err)
	}
	if def.OriginOrgID != nil {
		t.Fatalf("created-as-shared origin = %v, want nil", def.OriginOrgID)
	}
	c := newConverter(d)
	if _, err := c.Unshare(ctx, def.ID, uuid.Must(uuid.NewV7())); !errors.Is(err, shared.ErrNotFound) {
		t.Fatalf("unknown target err = %v, want ErrNotFound", err)
	}
	if _, err := c.Unshare(ctx, uuid.Must(uuid.NewV7()), a); !errors.Is(err, shared.ErrNotFound) {
		t.Fatalf("unknown definition err = %v, want ErrNotFound", err)
	}
	bProj, _, _, _, _ := projectionRow(t, d, b, def.ID)
	got, err := c.Unshare(ctx, def.ID, b)
	if err != nil || got.RepoID != bProj {
		t.Fatalf("unshare to b = %+v, %v; want %s", got, err, bProj)
	}
	if projectionExists(t, d, a, def.ID) {
		t.Fatal("a's projection survived")
	}
}

func TestUnshareRefusedByATemplateDefinition(t *testing.T) {
	d := testdb.Open(t)
	q := gen.New(d.Pool())
	origin := seedOrg(t, q, "origin")
	repoID, _ := seedOwnRepo(t, d, origin, "infra", "https://git.example.com/acme/infra.git")
	c := newConverter(d)
	def, err := c.Share(ctx, origin, repoID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := shared.NewService(shared.NewSQLStore(d)).CreateTemplate(ctx, shared.TemplateDefinitionInput{
		Name: "site", SharedRepoID: def.ID, PlaybookPath: "site.yml",
	}); err != nil {
		t.Fatal(err)
	}
	p, err := c.PreviewUnshare(ctx, def.ID)
	if err != nil || !slices.Equal(p.Templates, []string{"site"}) {
		t.Fatalf("preview templates = %v (%v), want [site]", p.Templates, err)
	}
	if _, err := c.Unshare(ctx, def.ID, origin); !errors.Is(err, shared.ErrInUse) {
		t.Fatalf("err = %v, want ErrInUse", err)
	}
	if n := countProjections(t, d, def.ID); n != 1 {
		t.Fatalf("projections = %d, want 1 untouched", n)
	}
}

func TestDeletingTheOriginOrgClearsTheOrigin(t *testing.T) {
	d := testdb.Open(t)
	q := gen.New(d.Pool())
	origin := seedOrg(t, q, "origin")
	seedOrg(t, q, "stays")
	repoID, _ := seedOwnRepo(t, d, origin, "infra", "https://git.example.com/acme/infra.git")
	def, err := newConverter(d).Share(ctx, origin, repoID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool().Exec(ctx, `DELETE FROM organizations WHERE id = $1`, origin); err != nil {
		t.Fatal(err)
	}
	got, err := shared.NewService(shared.NewSQLStore(d)).GetRepo(ctx, def.ID)
	if err != nil || got.OriginOrgID != nil {
		t.Fatalf("after deleting the origin: %+v, %v; want origin nil", got, err)
	}
}

// A repo_sync trigger whose insert is in flight when "Make organization-only"
// starts (backlog 2.149 fix round 1): the unshare waits on the projection
// lock the insert's foreign key holds, and its usage check, taken after the
// lock, sees the committed trigger and refuses rather than cascading it
// away with the projection.
func TestUnshareSeesATriggerCommittedWhileItWaitedForTheLock(t *testing.T) {
	d := testdb.Open(t)
	q := gen.New(d.Pool())
	origin := seedOrg(t, q, "origin")
	late := seedOrg(t, q, "late")
	repoID, _ := seedOwnRepo(t, d, origin, "infra", "https://git.example.com/acme/infra.git")
	c := newConverter(d)
	def, err := c.Share(ctx, origin, repoID)
	if err != nil {
		t.Fatal(err)
	}
	lateProj, _, _, _, _ := projectionRow(t, d, late, def.ID)

	tx, err := d.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once committed
	trigID := uuid.Must(uuid.NewV7())
	if _, err := tx.Exec(ctx,
		`INSERT INTO job_triggers (id, org_id, kind, repo_id, name, preset, auth, signature_header, secret, rate_limit)
		 VALUES ($1, $2, 'repo_sync', $3, 'push', 'pulsix', 'hmac', 'X-Signature', $4, '{}'::jsonb)`,
		trigID, late, lateProj, []byte("secret")); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := c.Unshare(ctx, def.ID, origin)
		done <- err
	}()
	// Unshare must be blocked on the projection lock before the insert
	// commits, or the test would pass without the race.
	testdb.WaitForLockWaiter(t, "git_repos", 10*time.Second)
	select {
	case err := <-done:
		t.Fatalf("unshare did not wait for the trigger insert: %v", err)
	default:
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var unshareErr error
	select {
	case unshareErr = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("unshare never finished")
	}
	var used *shared.UsedElsewhereError
	if !errors.As(unshareErr, &used) || len(used.Orgs) != 1 || used.Orgs[0].OrgID != late {
		t.Fatalf("err = %v, want the late trigger's organization named", unshareErr)
	}
	var n int
	if err := d.Pool().QueryRow(ctx, `SELECT count(*) FROM job_triggers WHERE id = $1`, trigID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("trigger left = %d (%v), want it kept", n, err)
	}
}
