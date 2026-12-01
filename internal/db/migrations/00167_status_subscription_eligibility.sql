-- +goose Up
-- Status page subscriptions, fix round 1, M2 (plan 2026-12-01-status-pages-
-- 5C-3-subscriptions R18): only what happens after a page could send is
-- mailed. A page can send from subscriptions_since on: the moment it was
-- last both published and switched on (NULL while it is not). A link can
-- carry news from its created_at on, and an incident update is news by
-- its recorded_at. All three are the database's clock (fix round 2), so a
-- manager's clock never moves the boundary.

ALTER TABLE status_pages ADD COLUMN subscriptions_since timestamptz;
UPDATE status_pages SET subscriptions_since = now() WHERE published AND subscriptions_enabled;

-- Every writer keeps subscriptions_since, older managers included: set
-- when a page becomes published and switched on, cleared when it stops
-- being either. Becoming eligible again also forgets what the round saw of
-- the page's announcements, so nothing from the time it was off is news.
-- +goose StatementBegin
CREATE FUNCTION status_pages_subscriptions_since() RETURNS trigger AS $$
BEGIN
  IF NOT (NEW.published AND NEW.subscriptions_enabled) THEN
    NEW.subscriptions_since := NULL;
  ELSIF TG_OP = 'UPDATE' AND NOT (OLD.published AND OLD.subscriptions_enabled) THEN
    NEW.subscriptions_since := now();
    DELETE FROM status_page_announced WHERE org_id = NEW.org_id AND page_id = NEW.id;
  ELSIF NEW.subscriptions_since IS NULL THEN
    -- An insert keeps a given time (a restored backup's row).
    NEW.subscriptions_since := now();
  END IF;
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

CREATE TRIGGER status_pages_subscriptions_since
  BEFORE INSERT OR UPDATE ON status_pages
  FOR EACH ROW EXECUTE FUNCTION status_pages_subscriptions_since();

-- When an incident or a maintenance window was linked to a page. Rows
-- older than this migration count as linked now.
ALTER TABLE incident_pages ADD COLUMN created_at timestamptz NOT NULL DEFAULT now();
-- When the database recorded an update; created_at stays the manager's
-- stamp the page shows.
ALTER TABLE incident_updates ADD COLUMN recorded_at timestamptz NOT NULL DEFAULT now();
ALTER TABLE maintenance_window_pages ADD COLUMN created_at timestamptz NOT NULL DEFAULT now();

-- +goose Down
-- Development databases only (docs/upgrades.md: migrations only go up).
ALTER TABLE maintenance_window_pages DROP COLUMN created_at;
ALTER TABLE incident_updates DROP COLUMN recorded_at;
ALTER TABLE incident_pages DROP COLUMN created_at;
DROP TRIGGER status_pages_subscriptions_since ON status_pages;
DROP FUNCTION status_pages_subscriptions_since();
ALTER TABLE status_pages DROP COLUMN subscriptions_since;
