# Disk discovery skips pseudo filesystems and runtime mounts (backlog 3.142) — implementation plan

**Goal:** on Linux the disk check discovers one `nsfs` mount per running container plus sizeless kernel filesystems (`proc`, `sysfs`, `cgroup2`, ...). Discovery skips them; real partitions, ZFS, NFS and CIFS stay.

**Architecture:** agent-only, in `internal/agent/checks/plugins/disk/platform.go`. The default branch of `discoveredMount` gets a Linux deny-list of filesystem types and a deny-list of runtime state paths. No manager, migration or protocol change.

**Spec:** `docs/BACKLOG.md` row 3.142.

## Global Constraints
- Darwin and Windows results do not change. An explicit `mounts` list still bypasses every filter.

## Rulings
- **R1 Separate `linuxPseudoFilesystems` set; `pseudoFilesystems` stays as is** — darwin reuses `pseudoFilesystems`, so adding Linux types there would change darwin results (e.g. `proc`). The Linux default branch checks both sets — cost if wrong: one more map to keep in sync.
- **R2 Path rule on whole components, directory itself included** — `mp == p || HasPrefix(mp, p+"/")` on a cleaned mount point, so `/run/dockerfoo` stays and `/run/docker` plus `/run/docker/netns/x` go — cost if wrong: a real mount under a similarly named path is missed.
- **R3 Only the listed paths are skipped** — `/var/lib/docker` (often its own partition) stays discovered; its `overlay2/*/merged` mounts are already dropped by fstype `overlay`.
- **R4 Deny-list, not `Partitions(all=false)`** — that would drop ZFS and network shares.

## Review Focus
- Docker host table: only `/` and `/var/lib/docker` remain (`TestDiscoveredMountLinuxDockerHost`).
- Proxmox table: ZFS, NFS, CIFS stay; `fuse.lxcfs` goes (`TestDiscoveredMountLinuxProxmoxHost`).
- Component matching and darwin/windows untouched (`TestDiscoveredMountLinuxRuntimePaths`, existing darwin tests).
- Explicit `mounts` bypass (`TestDiskExplicitMountsBypassLinuxFilter`).

## Tasks
1. Plan. Commit `docs: plan for backlog 3.142`.
2. Tests in `platform_test.go`, then `platform.go` implementation. Commit `fix(agent): skip kernel pseudo filesystems and container runtime mounts in disk discovery`.
3. Backlog row 3.142 to done. Commit `docs: backlog 3.142 done`.
