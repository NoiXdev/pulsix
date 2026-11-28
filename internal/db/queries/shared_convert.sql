-- Backlog 2.149: turning an organization's own repository into a shared
-- one and back (internal/shared/convert.go). Every statement runs inside
-- one instance transaction with no organization bound, so git_repos'
-- org_isolation_bypass policy admits every organization's row — the same
-- posture as queries/shared.sql.

-- name: LockOrgRepo :one
-- The repository being made shared, locked until the conversion commits: a
-- second conversion of the same row waits here and then sees it is already
-- a projection; a sync finishing meanwhile waits and then writes the same
-- row, which keeps its id.
SELECT id, org_id, name, url, branch, subpath, shared_repo_id
FROM git_repos
WHERE org_id = @org_id AND id = @id
FOR UPDATE;

-- name: ListReposExcept :many
-- Every other repository row of every organization: the name collision
-- check and the same-URL information of "Make shared".
SELECT id, org_id, name, url, shared_repo_id
FROM git_repos
WHERE id <> @exclude_id
ORDER BY org_id, id;

-- name: CreateSharedRepoFrom :one
INSERT INTO shared_repos (id, name, url, branch, subpath, origin_org_id)
VALUES (@id, @name, @url, @branch, @subpath, @origin_org_id)
RETURNING *;

-- name: LinkRepoToDefinition :execrows
-- Turns an organization's own row into its projection of a definition. Only
-- the marker changes: the credential, the key pin, the sync state and every
-- dependant stay on the same id.
UPDATE git_repos SET shared_repo_id = @shared_repo_id::uuid, updated_at = now()
WHERE org_id = @org_id AND id = @id AND shared_repo_id IS NULL;

-- name: LockSharedRepo :one
-- The definition, locked against a concurrent edit or delete for the
-- length of "Make organization-only".
SELECT * FROM shared_repos WHERE id = @id FOR UPDATE;

-- name: SharedRepoTemplateNames :many
-- Template definitions that resolve against the shared repository: each
-- has a projection in every organization, so the repository cannot leave
-- the installation while one exists.
SELECT name FROM shared_job_templates WHERE shared_repo_id = @shared_repo_id ORDER BY name;

-- name: LockProjectionUsage :many
-- Every projection of a definition with what uses it, locked FOR UPDATE:
-- a playbook or a job trigger inserted concurrently takes a key-share lock
-- on the row it references and waits until the decision commits (the
-- argument of ListProjectedReposForUpdate in queries/shared.sql). Templates,
-- schedules, runs and template triggers reach a repository only through a
-- playbook, so no row of theirs can appear while no playbook exists.
SELECT r.id, r.org_id,
  (r.credential_id IS NOT NULL OR EXISTS (
     SELECT 1 FROM git_repo_vault_credentials v WHERE v.org_id = r.org_id AND v.repo_id = r.id
  ))::bool AS configured,
  EXISTS (SELECT 1 FROM playbooks p WHERE p.org_id = r.org_id AND p.repo_id = r.id)::bool AS has_playbook,
  EXISTS (
    SELECT 1 FROM job_templates t JOIN playbooks p ON p.org_id = t.org_id AND p.id = t.playbook_id
    WHERE p.org_id = r.org_id AND p.repo_id = r.id
  )::bool AS has_template,
  EXISTS (
    SELECT 1 FROM schedules s
    JOIN job_templates t ON t.org_id = s.org_id AND t.id = s.template_id
    JOIN playbooks p ON p.org_id = t.org_id AND p.id = t.playbook_id
    WHERE p.org_id = r.org_id AND p.repo_id = r.id
  )::bool AS has_schedule,
  EXISTS (
    SELECT 1 FROM jobs j
    JOIN job_templates t ON t.org_id = j.org_id AND t.id = j.template_id
    JOIN playbooks p ON p.org_id = t.org_id AND p.id = t.playbook_id
    WHERE p.org_id = r.org_id AND p.repo_id = r.id
  )::bool AS has_run,
  EXISTS (
    SELECT 1 FROM job_triggers jt
    WHERE jt.org_id = r.org_id AND (jt.repo_id = r.id OR jt.template_id IN (
      SELECT t.id FROM job_templates t JOIN playbooks p ON p.org_id = t.org_id AND p.id = t.playbook_id
      WHERE p.org_id = r.org_id AND p.repo_id = r.id))
  )::bool AS has_trigger
FROM git_repos r
WHERE r.shared_repo_id = @shared_repo_id::uuid
ORDER BY r.org_id
FOR UPDATE OF r;

-- name: UnlinkRepoFromDefinition :one
-- Turns one organization's projection back into its own repository: only
-- the marker changes, the id and everything hanging off it stay.
UPDATE git_repos SET shared_repo_id = NULL, updated_at = now()
WHERE org_id = @org_id AND shared_repo_id = @shared_repo_id::uuid
RETURNING id;
