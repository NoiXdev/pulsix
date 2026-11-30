-- +goose Up
-- Personal notifications, plan 3 (backlog 4.44c, plan docs/superpowers/
-- plans/2026-11-30-browser-push-4.44c.md): browser push.

-- The installation's push key pair (VAPID, R2): one row, created by the
-- first manager to start (INSERT … ON CONFLICT DO NOTHING, then read back,
-- so concurrent managers converge on one pair). The private key is sealed
-- with the master key like instance_ca; the public key is what every
-- browser subscription is bound to. A pair that no longer opens (the
-- master key changed) is replaced, and every subscription goes with the
-- old public key (fix round 1, F8).
CREATE TABLE push_installation (
  id             integer PRIMARY KEY DEFAULT 1 CHECK (id = 1),
  public_key     bytea NOT NULL,
  private_sealed bytea NOT NULL,
  created_at     timestamptz NOT NULL DEFAULT now()
);

-- A person's browsers (R4): one row per push endpoint, which is unique —
-- a second person turning push on in the same browser profile takes it
-- over by deleting the row and inserting their own (R5). session_id is the
-- session that registered or last confirmed it (R6): signing out that
-- session removes it; confirmed_at is when a page load last confirmed it,
-- and the reaper removes a browser not confirmed for 30 days (fix round 1,
-- F7). last_unreachable_at is the latest attempt that could not reach its
-- push service: while it is newer than last_delivered_at, the person's
-- settings say so (F2: the notice is the person's own, not the
-- installation's). browser and system are coarse names read from the
-- User-Agent at registration. No organization: row-level security hides
-- every row from an organization's scope, and every query is keyed by the
-- session's user.
CREATE TABLE push_subscriptions (
  id                uuid PRIMARY KEY,
  user_id           uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  session_id        uuid,
  endpoint          text NOT NULL UNIQUE CHECK (endpoint LIKE 'https://%' AND length(endpoint) <= 1024),
  p256dh            bytea NOT NULL CHECK (length(p256dh) = 65),
  auth              bytea NOT NULL CHECK (length(auth) = 16),
  browser           text NOT NULL DEFAULT '',
  system            text NOT NULL DEFAULT '',
  created_at          timestamptz NOT NULL DEFAULT now(),
  confirmed_at        timestamptz NOT NULL DEFAULT now(),
  last_delivered_at   timestamptz,
  last_unreachable_at timestamptz
);
CREATE INDEX push_subscriptions_confirmed_idx ON push_subscriptions (confirmed_at);
CREATE INDEX push_subscriptions_user_idx ON push_subscriptions (user_id);
CREATE INDEX push_subscriptions_session_idx ON push_subscriptions (session_id) WHERE session_id IS NOT NULL;

ALTER TABLE push_subscriptions ENABLE ROW LEVEL SECURITY;
ALTER TABLE push_subscriptions FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation_bypass ON push_subscriptions
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

-- The personal push queue and log (R7), the mail table's twin (00158):
-- one row per notice and browser. A removed browser takes its rows with
-- it, and so does leaving the organization. status: pending until sent;
-- sent; failed after the last attempt or a permanent refusal; skipped when,
-- at sending, the person may no longer see the event; cancelled when the
-- person's push cell no longer wants it. push_text is the line as last
-- rendered for sending.
CREATE TABLE personal_notify_pushes (
  id              uuid PRIMARY KEY,
  org_id          uuid NOT NULL,
  user_id         uuid NOT NULL,
  subscription_id uuid NOT NULL REFERENCES push_subscriptions (id) ON DELETE CASCADE,
  event           text NOT NULL CHECK (event IN ('run_request_waiting', 'device_waiting', 'alert_critical',
                                                 'alert_warning', 'alert_unknown', 'alert_resolved', 'run_failed')),
  summary         boolean NOT NULL DEFAULT false,
  count           integer NOT NULL DEFAULT 1 CHECK (count >= 1),
  subject         jsonb NOT NULL DEFAULT '{}'::jsonb,
  link            text NOT NULL DEFAULT '',
  host_id         uuid,
  status          text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'sent', 'failed', 'skipped', 'cancelled')),
  attempts        integer NOT NULL DEFAULT 0,
  due_at          timestamptz NOT NULL DEFAULT now(),
  locked_until    timestamptz,
  last_error      text NOT NULL DEFAULT '',
  push_text       text NOT NULL DEFAULT '',
  created_at      timestamptz NOT NULL DEFAULT now(),
  finished_at     timestamptz,
  FOREIGN KEY (org_id, user_id) REFERENCES org_memberships (org_id, user_id) ON DELETE CASCADE
);
CREATE INDEX personal_notify_pushes_due_idx ON personal_notify_pushes (due_at) WHERE status = 'pending';
CREATE INDEX personal_notify_pushes_key_idx ON personal_notify_pushes (subscription_id, org_id, event, due_at DESC);
CREATE INDEX personal_notify_pushes_log_idx ON personal_notify_pushes (user_id, created_at DESC);
CREATE INDEX personal_notify_pushes_age_idx ON personal_notify_pushes (created_at);
CREATE INDEX personal_notify_pushes_member_idx ON personal_notify_pushes (org_id, user_id);

ALTER TABLE personal_notify_pushes ENABLE ROW LEVEL SECURITY;
ALTER TABLE personal_notify_pushes FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON personal_notify_pushes
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON personal_notify_pushes
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

-- +goose Down
DROP TABLE personal_notify_pushes;
DROP TABLE push_subscriptions;
DROP TABLE push_installation;
