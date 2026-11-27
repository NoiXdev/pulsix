-- +goose Up
-- Virtualization clusters (backlog 3.133, spec
-- docs/superpowers/specs/2026-11-27-proxmox-check-design.md, "Generic
-- cluster model"), filled from the inventory the nodes' agents send. Only
-- the kind 'proxmox' exists. A cluster is keyed per organization and kind by
-- an identity the kind defines (Proxmox: the root CA's fingerprint and the
-- cluster's or a standalone node's name). extra holds the kind's own
-- cluster-wide state as the last reporting node saw it (members, quorum,
-- HA, Ceph).
CREATE TABLE virt_clusters (
  id          uuid PRIMARY KEY,
  org_id      uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  kind        text NOT NULL CHECK (kind IN ('proxmox')),
  identity    text NOT NULL CHECK (length(identity) BETWEEN 1 AND 255),
  name        text NOT NULL,
  standalone  boolean NOT NULL DEFAULT false,
  extra       jsonb NOT NULL DEFAULT '{}',
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now(),
  UNIQUE (org_id, kind, identity),
  UNIQUE (org_id, id)
);

-- A node is the Pulsix host whose agent reports it: one cluster per host.
-- Deleting the host deletes the node, its guests and its storages; a
-- cluster left without nodes is hidden and removed by the next inventory
-- of its organization. extra is the node's own kind state (version,
-- subscription, pending updates, replication jobs, quorum as it saw it).
CREATE TABLE virt_nodes (
  host_id     uuid PRIMARY KEY,
  org_id      uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  cluster_id  uuid NOT NULL,
  name        text NOT NULL,
  check_key   text NOT NULL,
  extra       jsonb NOT NULL DEFAULT '{}',
  reported_at timestamptz NOT NULL,
  UNIQUE (org_id, host_id),
  FOREIGN KEY (org_id, host_id) REFERENCES hosts (org_id, id) ON DELETE CASCADE,
  FOREIGN KEY (org_id, cluster_id) REFERENCES virt_clusters (org_id, id) ON DELETE CASCADE
);
CREATE INDEX virt_nodes_cluster_idx ON virt_nodes (cluster_id);

-- A guest is one per cluster and guest id (the Proxmox VMID): a migration
-- moves its node_host_id, never duplicates it. link_state and
-- match_host_id are the manager's link to the guest's own Pulsix host
-- (spec "Linking"): linked (match_host_id is the host), ambiguous (several
-- hosts match), contested (several guests match match_host_id and none
-- wins), none (match_host_id set when another guest won the host).
CREATE TABLE virt_guests (
  cluster_id       uuid NOT NULL,
  guest_id         text NOT NULL CHECK (length(guest_id) BETWEEN 1 AND 255),
  org_id           uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  node_host_id     uuid NOT NULL,
  type             text NOT NULL,
  name             text NOT NULL,
  status           text NOT NULL,
  should_run       boolean NOT NULL,
  ha_state         text NOT NULL DEFAULT '',
  cpu              double precision NOT NULL DEFAULT 0,
  cpus             double precision NOT NULL DEFAULT 0,
  memory_bytes     bigint NOT NULL DEFAULT 0,
  memory_max_bytes bigint NOT NULL DEFAULT 0,
  uptime_seconds   bigint NOT NULL DEFAULT 0,
  last_backup_at   timestamptz,
  smbios_uuid      text NOT NULL DEFAULT '',
  macs             text[] NOT NULL DEFAULT '{}',
  link_state       text NOT NULL DEFAULT 'none' CHECK (link_state IN ('none', 'linked', 'ambiguous', 'contested')),
  match_host_id    uuid,
  reported_at      timestamptz NOT NULL,
  PRIMARY KEY (cluster_id, guest_id),
  FOREIGN KEY (org_id, cluster_id) REFERENCES virt_clusters (org_id, id) ON DELETE CASCADE,
  FOREIGN KEY (org_id, node_host_id) REFERENCES virt_nodes (org_id, host_id) ON DELETE CASCADE,
  FOREIGN KEY (org_id, match_host_id) REFERENCES hosts (org_id, id) ON DELETE SET NULL (match_host_id)
);
CREATE INDEX virt_guests_node_idx ON virt_guests (node_host_id);
CREATE INDEX virt_guests_match_idx ON virt_guests (match_host_id) WHERE match_host_id IS NOT NULL;
CREATE INDEX virt_guests_org_idx ON virt_guests (org_id);

-- A storage as one node sees it: a shared storage has a row per node.
CREATE TABLE virt_storages (
  node_host_id uuid NOT NULL,
  name         text NOT NULL,
  org_id       uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  type         text NOT NULL,
  shared       boolean NOT NULL,
  active       boolean NOT NULL,
  used_bytes   bigint NOT NULL DEFAULT 0,
  total_bytes  bigint NOT NULL DEFAULT 0,
  PRIMARY KEY (node_host_id, name),
  FOREIGN KEY (org_id, node_host_id) REFERENCES virt_nodes (org_id, host_id) ON DELETE CASCADE
);

-- A host's remembered link to the guest its own agent runs in (fix round
-- 1, B1): keyed by cluster and guest id rather than living on the guest
-- row, so it survives the row's deletion while a guest migrates (the old
-- node may report first) or misses a round. missing_since is when the
-- guest was last found absent or no longer matching; the host is held for
-- the grace period (internal/virt, linkGrace) and no other guest takes it.
CREATE TABLE virt_host_links (
  host_id       uuid PRIMARY KEY,
  org_id        uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  cluster_id    uuid NOT NULL,
  guest_id      text NOT NULL,
  missing_since timestamptz,
  UNIQUE (org_id, host_id),
  FOREIGN KEY (org_id, host_id) REFERENCES hosts (org_id, id) ON DELETE CASCADE,
  FOREIGN KEY (org_id, cluster_id) REFERENCES virt_clusters (org_id, id) ON DELETE CASCADE
);

ALTER TABLE virt_clusters ENABLE ROW LEVEL SECURITY;
ALTER TABLE virt_clusters FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON virt_clusters
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON virt_clusters
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

ALTER TABLE virt_nodes ENABLE ROW LEVEL SECURITY;
ALTER TABLE virt_nodes FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON virt_nodes
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON virt_nodes
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

ALTER TABLE virt_guests ENABLE ROW LEVEL SECURITY;
ALTER TABLE virt_guests FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON virt_guests
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON virt_guests
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

ALTER TABLE virt_storages ENABLE ROW LEVEL SECURITY;
ALTER TABLE virt_storages FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON virt_storages
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON virt_storages
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

ALTER TABLE virt_host_links ENABLE ROW LEVEL SECURITY;
ALTER TABLE virt_host_links FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON virt_host_links
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON virt_host_links
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

-- +goose Down
-- Development databases only (docs/upgrades.md: migrations only go up).
DROP TABLE virt_host_links;
DROP TABLE virt_storages;
DROP TABLE virt_guests;
DROP TABLE virt_nodes;
DROP TABLE virt_clusters;
