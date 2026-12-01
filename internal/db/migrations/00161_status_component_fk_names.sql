-- +goose Up
-- Status components' foreign keys get names of their own (status pages
-- 5A-1, fix round 1, finding 8): internal/statuspages tells a write's
-- failures apart by constraint name (another page's section and a
-- vanished target are 422, a vanished page 404), and comparing exact names
-- it chose is safer than matching parts of the names Postgres generated.
-- A rename touches the catalog only.
ALTER TABLE status_components RENAME CONSTRAINT status_components_org_id_page_id_fkey TO status_components_page_fkey;
ALTER TABLE status_components RENAME CONSTRAINT status_components_page_id_section_id_fkey TO status_components_section_fkey;
ALTER TABLE status_components RENAME CONSTRAINT status_components_org_id_host_id_fkey TO status_components_host_fkey;
ALTER TABLE status_components RENAME CONSTRAINT status_components_org_id_group_id_fkey TO status_components_group_fkey;

-- +goose Down
-- Development databases only (docs/upgrades.md: migrations only go up).
ALTER TABLE status_components RENAME CONSTRAINT status_components_group_fkey TO status_components_org_id_group_id_fkey;
ALTER TABLE status_components RENAME CONSTRAINT status_components_host_fkey TO status_components_org_id_host_id_fkey;
ALTER TABLE status_components RENAME CONSTRAINT status_components_section_fkey TO status_components_page_id_section_id_fkey;
ALTER TABLE status_components RENAME CONSTRAINT status_components_page_fkey TO status_components_org_id_page_id_fkey;
