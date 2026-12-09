-- name: CreateAgentEnrollment :one
INSERT INTO agent_enrollments (id, org_id, zone_id, host_id, name_hint, secret_hash, max_uses, expires_at, created_by, job_id, rollout_link_id)
VALUES (sqlc.arg(id), sqlc.arg(org_id), sqlc.arg(zone_id), sqlc.narg(host_id), sqlc.narg(name_hint), sqlc.arg(secret_hash), sqlc.arg(max_uses), sqlc.arg(expires_at), sqlc.narg(created_by), sqlc.narg(job_id), sqlc.narg(rollout_link_id))
RETURNING *;

-- name: ListPendingAgentEnrollments :many
-- A rollout link's tokens (00154) are the link's business, minted by a
-- pairing exchange for one device; the Agents page's token list leaves
-- them out.
SELECT * FROM agent_enrollments
WHERE org_id = sqlc.arg(org_id) AND used_at IS NULL AND expires_at > sqlc.arg(now) AND rollout_link_id IS NULL
ORDER BY created_at;

-- name: DeleteAgentEnrollment :execrows
DELETE FROM agent_enrollments WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id) AND used_at IS NULL;

-- name: DeleteUnusedJobAgentEnrollments :execrows
-- Revokes the tokens a run's claim minted (spec 2026-11-25 B, migration
-- 00128) that are still unused: on a re-claim, a requeue and every terminal
-- path of the job. A used token keeps its row (the run view counts it).
DELETE FROM agent_enrollments
WHERE org_id = sqlc.arg(org_id) AND job_id = sqlc.arg(job_id) AND used_at IS NULL;

-- name: GetAgentEnrollmentOrg :one
-- Claim's first step, org-unscoped: the id is the token's public half.
SELECT org_id FROM agent_enrollments WHERE id = sqlc.arg(id);

-- name: LockAgentEnrollment :one
SELECT * FROM agent_enrollments WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id) FOR UPDATE;

-- name: ConsumeAgentEnrollmentUse :execrows
-- The use-count guard (the agent counterpart of MarkWorkerEnrollmentUsed,
-- generalized to multi-use): 1 affected row means this claim consumed a
-- use; 0 means the enrollment is exhausted, expired at now (the manager's
-- time, the clock that wrote expires_at; backlog 2.165), withdrawn or
-- unknown. For a multi-use token uses increments and
-- the row stays claimable until max_uses is reached; the single-use token
-- is just max_uses = 1, where that same statement flips used_at. One
-- conditional UPDATE inside the claim transaction — never a read-checked
-- write — is what keeps two concurrent claims of the last use from both
-- succeeding: the second claim's UPDATE sees the first's committed use and
-- matches 0 rows.
UPDATE agent_enrollments SET
  uses = uses + 1,
  used_at = CASE WHEN uses + 1 >= max_uses THEN now() ELSE used_at END
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id)
  AND used_at IS NULL
  AND uses < max_uses
  AND expires_at > sqlc.arg(now)::timestamptz;

-- name: GetHostAgent :one
-- One host's agent for its detail card, with the same certificate window
-- ListHostAgents reports.
SELECT sqlc.embed(h), c.not_after AS cert_not_after, ho.name AS host_name
FROM host_agents h
JOIN hosts ho ON ho.org_id = h.org_id AND ho.id = h.host_id
LEFT JOIN agent_certificates c ON c.serial = h.cert_serial
WHERE h.org_id = sqlc.arg(org_id) AND h.host_id = sqlc.arg(host_id);

-- name: ListHostAgents :many
-- The Agents page's rows: the agent plus the validity window of the
-- certificate it currently authenticates with (the join is by the active
-- serial, so a revoked predecessor's window never shows).
SELECT sqlc.embed(h), c.not_after AS cert_not_after, ho.name AS host_name
FROM host_agents h
JOIN hosts ho ON ho.org_id = h.org_id AND ho.id = h.host_id
LEFT JOIN agent_certificates c ON c.serial = h.cert_serial
WHERE h.org_id = sqlc.arg(org_id)
ORDER BY h.agent_name;

-- name: UpsertHostAgent :one
-- The active agent of a host: re-enrollment and certificate renewal both
-- replace the row in place (ON CONFLICT on the host primary key), so
-- exactly one agent row exists per host at any time. agent_certificates
-- carries the previous serials — the service marks the old one revoked in
-- the same transaction. Like last_seen, the configuration check (00089)
-- starts over: the new registration has not been compared yet. The
-- agent's reports — secrets (00086), local checks (00095), the status
-- page mode (00138) and the result drops (00144), which the heartbeat
-- writes together — start over on a re-enrollment, which may be
-- another agent, and are kept when keep_reports is set: a certificate
-- renewal is the same agent on a new serial, so what it last said about
-- its agent.yaml still holds, and resetting would leave its local checks
-- unresolved (their tuples unmeasured, their open alerts closed) until its
-- next heartbeat. The connection start (00088,
-- backlog 3.12c) is kept when the previous registration was last seen
-- within the reconnect gap — a renewal happens on a live connection, every
-- ~60 days, and must not restart the item expiry's wait — and otherwise
-- becomes NULL, so the first touch sets it (TouchAgentBySerial). The SET
-- list reads the row as it was before this update. The online period
-- (online_since, 00092, backlog 3.57) always starts over: last_seen is
-- NULL now, and the first touch under the new serial starts a new one.
INSERT INTO host_agents (host_id, org_id, agent_name, cert_serial, version)
VALUES (sqlc.arg(host_id), sqlc.arg(org_id), sqlc.arg(agent_name), sqlc.arg(cert_serial), sqlc.arg(version))
ON CONFLICT (host_id) DO UPDATE
SET agent_name = EXCLUDED.agent_name, cert_serial = EXCLUDED.cert_serial,
    version = EXCLUDED.version, last_seen = NULL, created_at = now(),
    connected_since = CASE
      WHEN host_agents.last_seen >= now() - make_interval(secs => sqlc.arg(reconnect_gap_seconds)::double precision)
      THEN host_agents.connected_since END,
    online_since = NULL,
    secret_names = CASE WHEN sqlc.arg(keep_reports)::boolean THEN host_agents.secret_names END,
    secrets_state = CASE WHEN sqlc.arg(keep_reports)::boolean THEN host_agents.secrets_state END,
    local_checks = CASE WHEN sqlc.arg(keep_reports)::boolean THEN host_agents.local_checks END,
    local_check_problems = CASE WHEN sqlc.arg(keep_reports)::boolean THEN host_agents.local_check_problems END,
    status_page = CASE WHEN sqlc.arg(keep_reports)::boolean THEN host_agents.status_page END,
    result_drops_since = CASE WHEN sqlc.arg(keep_reports)::boolean THEN host_agents.result_drops_since END,
    dropped_check_results = CASE WHEN sqlc.arg(keep_reports)::boolean THEN host_agents.dropped_check_results END,
    dropped_probe_results = CASE WHEN sqlc.arg(keep_reports)::boolean THEN host_agents.dropped_probe_results END,
    check_loss_count = CASE WHEN sqlc.arg(keep_reports)::boolean THEN host_agents.check_loss_count END,
    check_loss_oldest = CASE WHEN sqlc.arg(keep_reports)::boolean THEN host_agents.check_loss_oldest END,
    check_loss_newest = CASE WHEN sqlc.arg(keep_reports)::boolean THEN host_agents.check_loss_newest END,
    config_version = NULL, config_expected = NULL, config_checked_at = NULL
RETURNING *;

-- name: TouchAgentBySerial :exec
-- Org-unscoped heartbeat by serial: the gRPC stream has no org context
-- (the serial is the secret and is globally unique). The stream's open and
-- ingest pacing touch with this; they carry no secrets report, so the
-- stored one stays.
--
-- connected_since (00088, backlog 3.12c) is when the agent's current
-- connection began: kept while each touch follows the previous one within
-- the reconnect gap (agents' reconnectGap, 24 h), set to now() on the
-- first touch after a longer gap or when it is unknown (NULL: after an
-- enrollment, a registration after a longer gap — UpsertHostAgent — and
-- on every row right after the upgrade). A NULL last_seen with a known
-- start is a certificate renewal within the gap, which keeps it. The SET
-- list reads the row as it was before this update, so last_seen here is
-- the previous touch. The item expiry counts the agent only after
-- checks.MaxInterval plus a 30-minute margin connected.
--
-- online_since (00092, backlog 3.57) is when the agent's current online
-- period began, which an online client host's staleness is measured from:
-- kept while the previous touch is within the agents list's online window,
-- set to now() after a longer gap, after a registration (last_seen NULL)
-- and when it is unknown. The window is the row's own (agents.OnlineWindow,
-- backlog 3.58): heartbeats_per_online_window of the agent's reported
-- heartbeat interval (heartbeat_interval_s, 00119), never less than
-- online_window_floor_seconds, which is the whole window when the agent
-- never reported its interval. The gap that restarts the period is also
-- capped at buffer_window_seconds (agents.DisconnectBufferWindow): after
-- a gap the agent's disconnect buffer could not hold, its replay has lost
-- the head of the gap, and the replay hold (backlog 3.118) only arms on a
-- new period. The online verdict keeps the full window.
UPDATE host_agents SET last_seen = now(), version = sqlc.arg(version),
  connected_since = CASE
    WHEN connected_since IS NULL
      OR (last_seen IS NOT NULL
          AND last_seen < now() - make_interval(secs => sqlc.arg(reconnect_gap_seconds)::double precision))
    THEN now() ELSE connected_since END,
  online_since = CASE
    WHEN last_seen IS NULL OR online_since IS NULL
      OR last_seen < now() - make_interval(secs => LEAST(sqlc.arg(buffer_window_seconds)::double precision,
          GREATEST(sqlc.arg(online_window_floor_seconds)::double precision,
            sqlc.arg(heartbeats_per_online_window)::double precision * COALESCE(heartbeat_interval_s, 0))))
    THEN now() ELSE online_since END
WHERE cert_serial = sqlc.arg(serial);

-- name: RecordAgentHeartbeat :one
-- A heartbeat message (org-unscoped, by serial like TouchAgentBySerial):
-- last_seen, the build version, the agent's secrets report, its local
-- checks report (00095) and its probes_supported flag (00098, backlog
-- 3.79: here rather than in a statement of its own per heartbeat) in one
-- statement. The four report columns are NULL together for an agent that
-- sends no report (older than agent.yaml), so a downgrade reads as
-- unknown rather than keeping what a newer build said; an agent that
-- sends no flag (older than vantages) is not probe capable.
-- connected_since and online_since follow TouchAgentBySerial's rules,
-- word for word. The status page mode (00138, backlog 3.132) is NULL from
-- an agent older than the page. The statement answers with the names of
-- the agent's organization and host, which the manager sends back on the
-- heartbeat's ack for the agent's status page; no row for an unknown
-- serial, which the caller treats as no names. The result drops (00144,
-- backlog 3.27): the totals are replaced as sent, NULL from an agent older
-- than the count; the latest check loss only by a heartbeat that carries
-- one, so it outlives the agent's restart.
WITH updated AS (
UPDATE host_agents SET last_seen = now(), version = sqlc.arg(version),
  probes_supported = sqlc.arg(probes_supported),
  status_page = sqlc.narg(status_page),
  result_drops_since = sqlc.narg(result_drops_since)::timestamptz,
  dropped_check_results = sqlc.narg(dropped_check_results)::bigint,
  dropped_probe_results = sqlc.narg(dropped_probe_results)::bigint,
  check_loss_count = COALESCE(sqlc.narg(check_loss_count)::bigint, check_loss_count),
  check_loss_oldest = CASE WHEN sqlc.narg(check_loss_count)::bigint IS NULL
    THEN check_loss_oldest ELSE sqlc.narg(check_loss_oldest)::timestamptz END,
  check_loss_newest = CASE WHEN sqlc.narg(check_loss_count)::bigint IS NULL
    THEN check_loss_newest ELSE sqlc.narg(check_loss_newest)::timestamptz END,
  secret_names = sqlc.narg(secret_names)::text[], secrets_state = sqlc.narg(secrets_state),
  local_checks = CASE WHEN local_checks IS DISTINCT FROM sqlc.narg(local_checks)::jsonb
    THEN sqlc.narg(local_checks)::jsonb ELSE local_checks END,
  local_check_problems = CASE WHEN local_check_problems IS DISTINCT FROM sqlc.narg(local_check_problems)::text[]
    THEN sqlc.narg(local_check_problems)::text[] ELSE local_check_problems END,
  connected_since = CASE
    WHEN connected_since IS NULL
      OR (last_seen IS NOT NULL
          AND last_seen < now() - make_interval(secs => sqlc.arg(reconnect_gap_seconds)::double precision))
    THEN now() ELSE connected_since END,
  online_since = CASE
    WHEN last_seen IS NULL OR online_since IS NULL
      OR last_seen < now() - make_interval(secs => LEAST(sqlc.arg(buffer_window_seconds)::double precision,
          GREATEST(sqlc.arg(online_window_floor_seconds)::double precision,
            sqlc.arg(heartbeats_per_online_window)::double precision * COALESCE(heartbeat_interval_s, 0))))
    THEN now() ELSE online_since END
WHERE cert_serial = sqlc.arg(serial)
RETURNING org_id, host_id
)
SELECT o.name AS org_name, h.name AS host_name
FROM updated u
JOIN organizations o ON o.id = u.org_id
JOIN hosts h ON h.org_id = u.org_id AND h.id = u.host_id;

-- name: ListAgentLocalChecks :many
-- The local checks reports (00095) of the listed hosts' agents, for the
-- check resolution of several hosts at once. A host without an agent has
-- no row; NULL columns are "unknown".
SELECT host_id, local_checks, local_check_problems
FROM host_agents
WHERE org_id = sqlc.arg(org_id) AND host_id = ANY(sqlc.arg(host_ids)::uuid[]);

-- name: RecordAgentConfigCheck :exec
-- One configuration comparison of the heartbeat path (org-unscoped, by
-- serial like RecordAgentHeartbeat; backlog 3.13c, migration 00089): the
-- version the agent reported, the one the manager resolved, and when. The
-- row is only written when something changed — either version — or the
-- stored check is older than rewrite_after_seconds (agents'
-- configCheckRewrite), so an agent that stays in step adds no row write
-- per heartbeat while the check's age still tells the GUI it is recent.
-- IS DISTINCT FROM treats the NULLs of a never-compared row as different.
UPDATE host_agents SET config_version = sqlc.arg(config_version)::text,
  config_expected = sqlc.arg(config_expected)::text, config_checked_at = now()
WHERE cert_serial = sqlc.arg(serial)
  AND (config_version IS DISTINCT FROM sqlc.arg(config_version)::text
    OR config_expected IS DISTINCT FROM sqlc.arg(config_expected)::text
    OR config_checked_at IS NULL
    OR config_checked_at < now() - make_interval(secs => sqlc.arg(rewrite_after_seconds)::double precision));

-- name: DeleteHostAgent :execrows
DELETE FROM host_agents WHERE org_id = sqlc.arg(org_id) AND host_id = sqlc.arg(host_id);

-- name: InsertAgentCertificate :exec
-- The validity window comes from the issued leaf; it is display data (the
-- agent renews from its own certificate, the manager never re-reads this).
-- public_key_sha256 binds the row to the agent's key, which adoption
-- after a restore compares against (backlog 7.47).
INSERT INTO agent_certificates (serial, org_id, host_id, not_before, not_after, public_key_sha256)
VALUES (sqlc.arg(serial), sqlc.arg(org_id), sqlc.arg(host_id), sqlc.arg(not_before), sqlc.arg(not_after), sqlc.narg(public_key_sha256));

-- name: LockLiveAgentCertificate :execrows
-- A renewal's proof, inside its own transaction, that the serial it renews
-- from is still the host's live certificate (backlog 7.18). FOR UPDATE
-- orders it against a concurrent revoke: whichever commits first, the other
-- sees it, so a revoked agent cannot renew itself back into the registry.
SELECT 1 FROM agent_certificates
WHERE serial = sqlc.arg(serial) AND org_id = sqlc.arg(org_id) AND host_id = sqlc.arg(host_id) AND revoked_at IS NULL
FOR UPDATE;

-- name: RevokeAgentCertificates :exec
-- Idempotent: a second revoke keeps the first timestamp.
UPDATE agent_certificates SET revoked_at = now()
WHERE org_id = sqlc.arg(org_id) AND host_id = sqlc.arg(host_id) AND revoked_at IS NULL;

-- name: LookupAgentSerial :one
-- The gRPC authentication path, org-unscoped: a presented serial resolves
-- to its certificate and host; the caller decides revoked vs usable.
SELECT h.org_id, h.host_id, h.agent_name, h.version, h.last_seen, c.serial AS cert_serial_presented, c.revoked_at AS cert_revoked_at
FROM agent_certificates c
JOIN host_agents h ON h.org_id = c.org_id AND h.host_id = c.host_id
WHERE c.serial = sqlc.arg(serial);

-- name: LockHostAgentsByName :many
-- Certificate adoption after a restore (backlog 7.47): an agent
-- certificate names only its organization and agent name, and agent names
-- are not unique, so every matching row is locked and the caller refuses
-- unless exactly one matched. The lock holds until the adopted certificate
-- is registered, so a revocation or a renewal cannot slip in between the
-- checks and the swap.
SELECT host_id, org_id, agent_name, cert_serial, version FROM host_agents
WHERE org_id = sqlc.arg(org_id) AND agent_name = sqlc.arg(agent_name)
FOR UPDATE;

-- name: GetAgentCertificate :one
-- One certificate row by serial, inside the caller's org scope.
SELECT * FROM agent_certificates WHERE serial = sqlc.arg(serial);

-- name: NewestAgentCertificate :one
-- The host's newest certificate, revoked ones included: its start
-- (not_before, or created_at for a row written before migration 00039 that
-- its backfill could not reach) and its key fingerprint (NULL for a row
-- written before migration 00077). Rows that start in the same instant are
-- ordered by when they were written, then by serial, so the answer is stable.
SELECT COALESCE(not_before, created_at)::timestamptz AS started, public_key_sha256
FROM agent_certificates
WHERE org_id = sqlc.arg(org_id) AND host_id = sqlc.arg(host_id)
ORDER BY started DESC, created_at DESC, serial DESC
LIMIT 1;

-- name: UpsertHostFacts :execrows
-- The facts push's merge (RecordFacts, Task 8): the jsonb || concatenation
-- is an object merge where the RIGHT side wins for duplicate keys — every
-- reported key REPLACES its previous value, every key the agent did not
-- report survives untouched. That asymmetry is the semantics on purpose:
-- the agent sends the complete set each push, so an unreported key is a
-- stale fact from an older agent version, and keeping it (instead of
-- deleting it) is the simplest honest behavior — the operator still sees
-- what the host used to report. Stale keys are kept only while the
-- merged object stays at or under max_keys (agents.MaxStoredFacts, backlog
-- 7.56): a push whose merge would exceed it REPLACES the stored set with
-- the reported one, so keys can never accumulate without bound across
-- pushes. A set already above the cap (stored before it existed) is
-- replaced by the next push the same way. 0 affected rows is the caller's
-- ErrNotFound (unknown host, or one belonging to another organization).
UPDATE hosts SET
  facts = CASE
    WHEN (SELECT count(*) FROM jsonb_object_keys(COALESCE(facts, '{}'::jsonb) || sqlc.arg(facts)::jsonb)) <= sqlc.arg(max_keys)::integer
      THEN COALESCE(facts, '{}'::jsonb) || sqlc.arg(facts)::jsonb
    ELSE sqlc.arg(facts)::jsonb
  END,
  updated_at = now()
WHERE id = sqlc.arg(host_id) AND org_id = sqlc.arg(org_id);

-- name: UpsertFactTag :exec
-- One automatic fact tag (source = 'fact'): the guarded upsert — a manual
-- row for the same key ALWAYS wins, so the SELECT produces no row while
-- the operator's tag exists (nothing inserted, nothing updated), a manual
-- row that was removed re-admits the fact on the next push, and an
-- existing fact row is updated in place. The guard and the conflict
-- target are both (host_id, key): source is part of the primary key, so a
-- manual and a fact row for the same key coexist by design (00011) and
-- every reader merges them with manual winning.
INSERT INTO host_tags (host_id, org_id, key, value, source)
SELECT sqlc.arg(host_id), sqlc.arg(org_id), sqlc.arg(key), sqlc.arg(value), 'fact'
WHERE NOT EXISTS (
  SELECT 1 FROM host_tags
  WHERE host_id = sqlc.arg(host_id) AND key = sqlc.arg(key) AND source = 'manual'
)
ON CONFLICT (host_id, key, source) DO UPDATE SET value = EXCLUDED.value;

-- name: SetAgentHeartbeatInterval :exec
-- The agent's reported heartbeat interval (00119, backlog 3.58), by serial
-- and org-unscoped like the other stream writes; NULL when it reports
-- none. Written only when it changes.
UPDATE host_agents SET heartbeat_interval_s = sqlc.narg(interval_seconds)::integer
WHERE cert_serial = sqlc.arg(serial)
  AND heartbeat_interval_s IS DISTINCT FROM sqlc.narg(interval_seconds)::integer;

-- name: ListProbeCapableAgents :many
-- The organization's agents that report probes_supported, with their last
-- heartbeat and their reported heartbeat interval; the service applies the
-- online rule. A device a rollout link enrolled (00154) is left out while
-- it waits for approval, and for good when its link does not allow probing
-- (backlog 3.137b, owner decision 1): it is never a probe vantage.
SELECT a.host_id, a.last_seen, a.heartbeat_interval_s FROM host_agents a
WHERE a.org_id = sqlc.arg(org_id) AND a.probes_supported
  AND NOT EXISTS (
    SELECT 1 FROM rollout_devices d
    JOIN rollout_links l ON l.org_id = d.org_id AND l.id = d.link_id
    WHERE d.org_id = a.org_id AND d.host_id = a.host_id AND (d.approved_at IS NULL OR NOT l.allow_probing))
ORDER BY a.host_id;

-- name: ListHostsWithAgent :many
-- The listed hosts that run an agent (spec 2026-11-25 assistant API gaps,
-- B): a run of a template with agent enrollment enrols the others. A host
-- without an agent has no row.
SELECT host_id FROM host_agents
WHERE org_id = sqlc.arg(org_id) AND host_id = ANY(sqlc.arg(host_ids)::uuid[]);
