-- +goose Up
-- Visitor e-mail subscriptions of status pages (backlog 5.8; spec 2026-12-01
-- status pages, "5C-3"; plan 2026-12-01-status-pages-5C-3-subscriptions).
-- internal/statussubs holds the rules; the constraints hold the shapes the
-- round and the dispatcher rely on.

-- The page's switch (off by default) and its optional privacy link (plan R9).
ALTER TABLE status_pages
  ADD COLUMN subscriptions_enabled boolean NOT NULL DEFAULT false,
  ADD COLUMN privacy_url text NOT NULL DEFAULT '' CHECK (length(privacy_url) <= 500);

-- One row per subscribed address and page. A pending row (confirmed_at NULL)
-- expires at expires_at and is deleted then (plan R4). No token is stored
-- (plan R2): confirm_hash and unsubscribe_hash are SHA-256 of tokens that
-- are derived from the master key, the subscriber id and, for the confirm
-- link, nonce. email is personal data: it is read only to send and for the
-- page's operators (plan R14).
CREATE TABLE status_page_subscribers (
  org_id           uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  page_id          uuid NOT NULL,
  id               uuid PRIMARY KEY,
  email            text NOT NULL CHECK (length(email) BETWEEN 3 AND 254),
  nonce            bytea NOT NULL CHECK (length(nonce) = 16),
  confirm_hash     bytea CHECK (length(confirm_hash) = 32),
  unsubscribe_hash bytea NOT NULL CHECK (length(unsubscribe_hash) = 32),
  created_at       timestamptz NOT NULL,
  confirm_sent_at  timestamptz NOT NULL,
  expires_at       timestamptz,
  confirmed_at     timestamptz,
  UNIQUE (org_id, id),
  CHECK ((confirmed_at IS NULL) = (expires_at IS NOT NULL)),
  FOREIGN KEY (org_id, page_id) REFERENCES status_pages (org_id, id) ON DELETE CASCADE
);
CREATE UNIQUE INDEX status_page_subscribers_address_idx ON status_page_subscribers (page_id, lower(email));
CREATE UNIQUE INDEX status_page_subscribers_confirm_idx ON status_page_subscribers (confirm_hash) WHERE confirm_hash IS NOT NULL;
CREATE UNIQUE INDEX status_page_subscribers_unsubscribe_idx ON status_page_subscribers (unsubscribe_hash);
CREATE INDEX status_page_subscribers_expiry_idx ON status_page_subscribers (expires_at) WHERE expires_at IS NOT NULL;
CREATE INDEX status_page_subscribers_org_idx ON status_page_subscribers (org_id, page_id);

ALTER TABLE status_page_subscribers ENABLE ROW LEVEL SECURITY;
ALTER TABLE status_page_subscribers FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON status_page_subscribers
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON status_page_subscribers
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

-- The outbox (plan R1, R12, R13): one row per mail to one subscriber. It
-- names what the mail is about, never the address or a token; the mail is
-- rendered when it is sent. A pending row nobody has claimed yet
-- (attempts = 0) gathers a burst's further updates (update_ids). due_at,
-- locked_until and the retries are on the database clock.
CREATE TABLE status_page_mails (
  id            uuid PRIMARY KEY,
  org_id        uuid NOT NULL,
  subscriber_id uuid NOT NULL,
  kind          text NOT NULL CHECK (kind IN ('confirm', 'incident', 'maintenance')),
  -- The incident or the maintenance window; NULL for a confirmation mail.
  ref_id        uuid,
  what          text NOT NULL DEFAULT '' CHECK (what IN ('', 'announced', 'changed', 'started')),
  update_ids    uuid[] NOT NULL DEFAULT '{}',
  status        text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'sent', 'failed', 'skipped')),
  attempts      integer NOT NULL DEFAULT 0,
  due_at        timestamptz NOT NULL,
  locked_until  timestamptz,
  last_error    text NOT NULL DEFAULT '',
  created_at    timestamptz NOT NULL DEFAULT now(),
  finished_at   timestamptz,
  CHECK ((kind = 'confirm') = (ref_id IS NULL)),
  FOREIGN KEY (org_id, subscriber_id) REFERENCES status_page_subscribers (org_id, id) ON DELETE CASCADE
);
CREATE INDEX status_page_mails_due_idx ON status_page_mails (due_at) WHERE status = 'pending';
-- The burst a fan-out joins (plan R12): at most one unclaimed mail per
-- subscriber and incident or window.
CREATE UNIQUE INDEX status_page_mails_open_idx ON status_page_mails (subscriber_id, kind, ref_id)
  WHERE status = 'pending' AND attempts = 0 AND ref_id IS NOT NULL;
CREATE INDEX status_page_mails_subscriber_idx ON status_page_mails (org_id, subscriber_id);
CREATE INDEX status_page_mails_finished_idx ON status_page_mails (finished_at) WHERE finished_at IS NOT NULL;

ALTER TABLE status_page_mails ENABLE ROW LEVEL SECURITY;
ALTER TABLE status_page_mails FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON status_page_mails
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON status_page_mails
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

-- Events the round fanned out per page (plan R11): u:<incident update id>.
-- At most one mail per subscriber per event, across rounds and managers.
CREATE TABLE status_page_mail_events (
  org_id     uuid NOT NULL,
  page_id    uuid NOT NULL,
  event_key  text NOT NULL CHECK (length(event_key) BETWEEN 1 AND 100),
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (page_id, event_key),
  FOREIGN KEY (org_id, page_id) REFERENCES status_pages (org_id, id) ON DELETE CASCADE
);
CREATE INDEX status_page_mail_events_age_idx ON status_page_mail_events (created_at);
CREATE INDEX status_page_mail_events_org_idx ON status_page_mail_events (org_id, page_id);

ALTER TABLE status_page_mail_events ENABLE ROW LEVEL SECURITY;
ALTER TABLE status_page_mail_events FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON status_page_mail_events
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON status_page_mail_events
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

-- What the round last saw of each announcement on a page (plan R10): the
-- fingerprint of its public words and timetable, and the start of the
-- stretch whose start was mailed.
CREATE TABLE status_page_announced (
  org_id      uuid NOT NULL,
  page_id     uuid NOT NULL,
  window_id   uuid NOT NULL,
  fingerprint text NOT NULL CHECK (length(fingerprint) = 64),
  started_for timestamptz,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (page_id, window_id),
  FOREIGN KEY (org_id, page_id) REFERENCES status_pages (org_id, id) ON DELETE CASCADE,
  FOREIGN KEY (org_id, window_id) REFERENCES maintenance_windows (org_id, id) ON DELETE CASCADE
);
CREATE INDEX status_page_announced_page_idx ON status_page_announced (org_id, page_id);
CREATE INDEX status_page_announced_window_idx ON status_page_announced (org_id, window_id);

ALTER TABLE status_page_announced ENABLE ROW LEVEL SECURITY;
ALTER TABLE status_page_announced FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON status_page_announced
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON status_page_announced
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

-- The round's look-back over recent incident updates (plan R11).
CREATE INDEX incident_updates_created_idx ON incident_updates (created_at);

-- +goose Down
-- Development databases only (docs/upgrades.md: migrations only go up).
DROP INDEX incident_updates_created_idx;
DROP TABLE status_page_announced;
DROP TABLE status_page_mail_events;
DROP TABLE status_page_mails;
DROP TABLE status_page_subscribers;
ALTER TABLE status_pages DROP COLUMN privacy_url, DROP COLUMN subscriptions_enabled;
