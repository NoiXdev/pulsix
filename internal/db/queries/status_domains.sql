-- Custom domains of status pages (backlog 5.2; migration 00165; plan
-- 2026-12-01-status-pages-5C-2-custom-domains). The admin side runs scoped
-- to the page's organization; the public side and the re-check round read
-- across organizations.

-- name: GetStatusPageDomain :one
SELECT * FROM status_page_domains WHERE org_id = sqlc.arg(org_id) AND page_id = sqlc.arg(page_id);

-- name: UpsertStatusPageDomain :one
-- A new claim, or a different domain in place of the page's old one: it
-- starts unverified with its own token (plan R3).
INSERT INTO status_page_domains (org_id, page_id, domain, token)
VALUES (sqlc.arg(org_id), sqlc.arg(page_id), sqlc.arg(domain), sqlc.arg(token))
ON CONFLICT (page_id) DO UPDATE SET domain = EXCLUDED.domain, token = EXCLUDED.token,
  verified_at = NULL, unverified_at = NULL, checked_at = NULL, failures = 0,
  failing_since = NULL, last_result = '', created_at = now()
RETURNING *;

-- name: DeleteStatusPageDomain :execrows
DELETE FROM status_page_domains WHERE org_id = sqlc.arg(org_id) AND page_id = sqlc.arg(page_id);

-- name: SaveStatusPageDomainCheck :execrows
-- A check's result, written only to the claim it was made for: a domain
-- changed or removed meanwhile is left alone (plan R7), and so is a claim
-- another check wrote after this one read it (fix round 1, M1).
UPDATE status_page_domains SET verified_at = sqlc.narg(verified_at), unverified_at = sqlc.narg(unverified_at),
  checked_at = sqlc.arg(checked_at), failures = sqlc.arg(failures), failing_since = sqlc.narg(failing_since),
  last_result = sqlc.arg(last_result)
WHERE org_id = sqlc.arg(org_id) AND page_id = sqlc.arg(page_id) AND domain = sqlc.arg(domain) AND token = sqlc.arg(token)
  AND checked_at IS NOT DISTINCT FROM sqlc.narg(prev_checked_at);

-- name: ListDueStatusPageDomains :many
-- The re-check round (plan R6): claims never checked or last checked
-- before due, or before due_error when the last lookup failed (fix round
-- 1, M5), across organizations, oldest first.
SELECT * FROM status_page_domains
WHERE checked_at IS NULL OR checked_at <= sqlc.arg(due)
   OR (last_result = 'error' AND checked_at <= sqlc.arg(due_error))
ORDER BY checked_at NULLS FIRST, page_id
LIMIT sqlc.arg(max_rows);

-- name: ListStatusPageDomainClaims :many
-- Every domain whose control was proven (verified now, or verified before
-- and given up after lapsed_after), with the page serving it, if any
-- (plan R10; fix round 1, C1 and I1; fix round 2, N1). A claim never
-- verified, or given up before lapsed_after, routes nothing, so it is
-- left out.
SELECT domain,
       COALESCE((array_agg(page_id) FILTER (WHERE verified_at IS NOT NULL))[1], '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS serving_page
FROM status_page_domains
GROUP BY domain
HAVING bool_or(verified_at IS NOT NULL OR unverified_at > sqlc.arg(lapsed_after));

-- name: GetPublishedStatusPageByDomain :one
-- The public page a verified domain serves, across organizations: the
-- claim and the page are joined in the database, so a domain can only
-- ever name its own page (plan R9), and only the page the caller's index
-- names, so a stale index never reads another page (fix round 1, I1).
SELECT sqlc.embed(p),
       COALESCE((SELECT l.sha256 FROM status_page_logos l WHERE l.org_id = p.org_id AND l.page_id = p.id), '')::text AS logo_hash
FROM status_page_domains d
JOIN status_pages p ON p.org_id = d.org_id AND p.id = d.page_id
WHERE d.domain = sqlc.arg(domain) AND d.page_id = sqlc.arg(page_id) AND d.verified_at IS NOT NULL AND p.published;

-- name: GetPublishedStatusPageLogoByDomain :one
SELECT l.png FROM status_page_domains d
JOIN status_pages p ON p.org_id = d.org_id AND p.id = d.page_id
JOIN status_page_logos l ON l.org_id = p.org_id AND l.page_id = p.id
WHERE d.domain = sqlc.arg(domain) AND d.page_id = sqlc.arg(page_id) AND d.verified_at IS NOT NULL AND p.published;
