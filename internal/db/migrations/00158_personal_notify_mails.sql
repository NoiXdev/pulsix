-- +goose Up
-- Personal notifications, plan 2 (backlog 4.44b, plan docs/superpowers/
-- plans/2026-11-30-personal-email-4.44b.md): e-mail to the person. One row
-- is one mail, and the table is both the personal mail queue and the
-- person's own delivery log (R1). Like the in-app items, a row names only
-- what the mail is about (subject holds names, never values, details or
-- output) and links relative to the organization's pages; it goes with the
-- membership.
--
-- status: pending until sent; sent; failed after the last attempt; skipped
-- when, at sending, the person may no longer see the event (R7); cancelled
-- when, at sending, the person's e-mail cell no longer wants it (fix round
-- 1, F2: re-resolved before every attempt, with host_id's monitoring
-- groups for an alert; a summary's host is its first notice's). A pending
-- summary gathers a burst's further notices until it is claimed (R5):
-- attempts = 0 and locked_until IS NULL. due_at, locked_until and the
-- retry schedule are on the database clock, like the outbox's (2.80).
-- mail_subject is the subject as last rendered for sending.
CREATE TABLE personal_notify_mails (
  id           uuid PRIMARY KEY,
  org_id       uuid NOT NULL,
  user_id      uuid NOT NULL,
  event        text NOT NULL CHECK (event IN ('run_request_waiting', 'device_waiting', 'alert_critical',
                                              'alert_warning', 'alert_unknown', 'alert_resolved', 'run_failed')),
  summary      boolean NOT NULL DEFAULT false,
  count        integer NOT NULL DEFAULT 1 CHECK (count >= 1),
  subject      jsonb NOT NULL DEFAULT '{}'::jsonb,
  link         text NOT NULL DEFAULT '',
  host_id      uuid,
  status       text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'sent', 'failed', 'skipped', 'cancelled')),
  attempts     integer NOT NULL DEFAULT 0,
  due_at       timestamptz NOT NULL DEFAULT now(),
  locked_until timestamptz,
  last_error   text NOT NULL DEFAULT '',
  mail_subject text NOT NULL DEFAULT '',
  created_at   timestamptz NOT NULL DEFAULT now(),
  finished_at  timestamptz,
  FOREIGN KEY (org_id, user_id) REFERENCES org_memberships (org_id, user_id) ON DELETE CASCADE
);
-- The dispatcher's claim: due pending rows.
CREATE INDEX personal_notify_mails_due_idx ON personal_notify_mails (due_at) WHERE status = 'pending';
-- The pass's burst look-up and the person's log.
CREATE INDEX personal_notify_mails_key_idx ON personal_notify_mails (user_id, org_id, event, due_at DESC);
CREATE INDEX personal_notify_mails_log_idx ON personal_notify_mails (user_id, created_at DESC);
CREATE INDEX personal_notify_mails_age_idx ON personal_notify_mails (created_at);
-- Removing a member cascades here by (org_id, user_id).
CREATE INDEX personal_notify_mails_member_idx ON personal_notify_mails (org_id, user_id);

ALTER TABLE personal_notify_mails ENABLE ROW LEVEL SECURITY;
ALTER TABLE personal_notify_mails FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON personal_notify_mails
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON personal_notify_mails
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

-- +goose Down
DROP TABLE personal_notify_mails;
