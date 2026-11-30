# A root agent runs only helpers in root-only locations (backlog 7.125) — implementation plan

**Goal:** close backlog row 7.125 (`grep -nE "^\| 7\.125 " docs/BACKLOG.md`): an agent running as root never executes a helper program (smartctl, zpool/zfs, pvesh, launchctl, a script check's interpreter or a command a script finds on its PATH) from a location that a user other than root can change. On macOS, Homebrew's `/opt/homebrew` (Apple silicon) and a Homebrew-owned `/usr/local/{bin,sbin}` (Intel) are user-owned, so malware running as that user could plant a `smartctl` that the root agent runs at the next check: a local privilege escalation.

**Architecture:** a small shared package `internal/agent/rootpath`. `Check(path)` resolves an absolute path one name at a time from `/`, following symlinks itself (at most 40), and requires every directory a name is looked up in, and the file or directory reached, to be owned by uid 0 and writable by neither group nor others (a Linux FUSE mount is refused). `ForProcess()` returns that check when the process's effective uid is 0 and nil otherwise; callers treat nil as "no check" (today's behaviour). The helpers' locators (smart, zfs) skip a found path that fails the check and, when nothing else is found, return an error that names the path and the reason. pvesh and launchctl are fixed paths checked before each run. The script plugin drops PATH entries that fail the check and, as root, also checks a script's `#!` interpreter (nested up to 4) with its own file checker.

**Spec:** the backlog row (security review 2026-11-30).

## Global Constraints
- Go layering per `CLAUDE.md`: unexported by default, injected dependencies (the guard is a field, tests use fakes), one responsibility per file.
- Tests per package with `go test -race -timeout 900s ./internal/agent/...` (never the whole module, never e2e). Tests needing root skip when not root; ownership cases otherwise go through a fake file system.
- `golangci-lint run` and `gofmt -s -l` on every touched package before each commit. No binaries committed.
- No change to the agent ↔ manager protocol, no migration, no agent.yaml format change.

## Rulings
- **R1 Owner uid 0, no group or other write bit, whatever the group** — `/Library/Application Support` is `root:admin 755` and passes; `/Applications` (`root:admin 775`) fails. Any process of an admin user could write a group-writable `admin` directory without a password, so the admin group is not trusted. This matches the script checker's existing Unix rule. — Cost if wrong: a helper under a root-owned, admin-writable directory is refused; the error says so.
- **R2 Gate on the effective uid, not on the OS** (`os.Geteuid() == 0`; Windows reports -1, so never). A non-root agent keeps today's behaviour everywhere. — Why: the dispatch; a non-root agent cannot be escalated to root by these files. — Cost if wrong: one condition.
- **R3 Windows is unchanged.** Its smartctl is only `%ProgramFiles%\smartmontools\bin` (never PATH), its script checks already judge access lists, and owner bits do not describe Windows rights. — Cost if wrong: a Windows rule later, in the same package with a build tag.
- **R4 No agent.yaml key for a helper path.** The documented ways to get a smartctl a root agent runs are a copy in the agent's own root-only helper directory on a Mac (`/Library/PulsixAgent/bin`, R13), or MacPorts, whose `/opt/local` is root-owned; `/opt/local/sbin/smartctl` and `/opt/local/bin/smartctl` become candidates. — Why: a new top-level key needs parser, Set, scheduler and plugin plumbing, and an older agent refuses a whole agent.yaml with an unknown key; the dispatch allows either way. — Cost if wrong: an additive key later; its path would go through the same `Check`.
- **R5 Unsafe and found is an error, not "not found".** smart reports `smartctl at <path> is not safe to run as root (<component> is owned by uid 501, not by root); install it in a root-owned location` as its host error; zfs returns the same shape instead of `errNotFound` (which reads as "no ZFS" and would hide the refusal). The first unsafe path found is named. — Cost if wrong: wording.
- **R6 The check runs on every lookup or run, not once.** A few lstat calls per helper start, negligible next to the process; a fixed Homebrew install takes effect without a restart, as today's per-Collect lookup does. — Cost if wrong: none.
- **R7 Script PATH as root keeps only entries that pass `Check` as directories;** a missing entry is dropped (it cannot be checked; the next run builds the PATH again). If nothing is left, PATH is `/nonexistent`, never empty: an empty PATH element means the working directory, and an unset PATH makes shells use a compiled-in default that includes `/usr/local/bin`. — Cost if wrong: a script that relied on `/usr/local/bin` as root no longer finds a command there; it must use an absolute path in a root-owned location.
- **R8 (corrected in fix round 1) The interpreter check uses the script plugin's own file checker**, so the program and its interpreter are judged identically. As root only (R2). The `#!` line is read from the first 256 bytes of the already-passed program (root-only, so it cannot change before the run); an interpreter that is not absolute is refused; nesting is followed up to 4 levels (Linux allows a few, macOS none). The filtered PATH guarantees root-only *directories*, not root-only commands: a root-owned `/usr/local/bin` may hold a link into a user-owned app. So the command `env` runs (`#!/usr/bin/env name`, or an argv starting with `env`) is looked up on the command PATH as execvp does and checked like an interpreter (R10). Commands a script body runs by name stay its author's business: the script is root's. — Cost if wrong: a script with an odd `#!` line is refused as root with a message naming its interpreter.
- **R9 (changed in fix round 1) One Unix walk.** The script checker's Unix side now calls `rootpath.Inspect` (what a path names, and the role of a refused place, which words the refusal as before); the generic walk stays for Windows (access lists, junctions) and is still tested on every platform through its fake. 3.137c's Go port of `root_only_path` is reconciled with `rootpath` at merge by the controller. — Cost if wrong: none for Unix; Windows keeps its own walk by design.

### Fix round 1 (review 2026-11-30)
- **R10 (F1, controller ruling) env's command is checked.** As root on a Mac the script PATH is only `/usr/bin:/bin:/usr/sbin:/sbin` (SIP-protected; `/usr/local` left out whoever owns it); elsewhere the root-only directories of the default PATH. The name `env` runs is resolved on that PATH (first executable non-directory, as execvp) and checked like an interpreter, through further `#!` lines. env options (`-S`, `-i`, `-P`, `-u` …) and a `PATH=` assignment are refused: they change the lookup and their spellings differ between implementations. A bound placeholder value that names env's command is refused as `valueRefused`, never echoed. Tests: `TestEnvCommand`, `TestEnvNameCheckedAsRoot`, `TestCommandEnvFiltersPathAsRoot`.
- **R11 (F2) User mounts on macOS are refused** by `statfs` `f_owner` != 0 ("on a file system mounted by uid N"), in `rootpath` and so in the script checker (R9). System volumes, devfs and what launchd mounts belong to root. Tests: fake-fs cases, `TestMountReason`, `TestUserMountRefusesAMountAUserMade` (real user mount, skipped without one).
- **R12 (F3) A group-writable `/usr/local` is refused on Linux too** (Debian's historical `root:staff 2775`): `staff` membership is root-equivalent there. Documented in `docs/upgrades.md`; no code exception.
- **R13 (F5, controller ruling) `/Library/PulsixAgent/bin`** (`rootpath.DarwinHelperDir`) is a root-only helper directory on Macs, made root:wheel 0755 by install.sh's macOS branch (3.137c's package to be reconciled by the controller) and tried first by the smartctl and ZFS locators on darwin. The uninstall leaves it with what an administrator put there. Tests: `TestSmartctlCandidates`, `TestFindSmartctlAsRoot`, `TestLocatorDarwinHelperDir`, `TestInstallScriptKnowsDarwin`.
- **R14 (F6)** Each helper's constructor is tested to pass the root guard through exactly as root (`TestHostLocatorGuardsAsRoot`, `TestNewGuardsPveshAsRoot`, `TestNewUnitListerGuardsAsRoot`, `TestNewGuardsAsRoot`); the chown test works in a root-owned directory under `/`.
- **Info (F7), accepted:** macOS extended ACLs are not seen (only root can set one on a root-owned object); Linux non-FUSE user mounts (udisks) report on-disk owners, and no built-in candidate points there; smart, zfs and pvesh inherit the agent's root-controlled environment; the shebang depth cap of 4 is near Linux's limit and only refuses more.

## Review Focus
1. A Homebrew-style symlink `/opt/homebrew/bin/smartctl → ../Cellar/...` is refused through its user-owned directory, and a root-owned symlink into a user-owned directory is refused too (`TestCheck` cases "link into a user directory", "user-owned directory on the way").
2. As root, a user-owned smartctl is skipped in favour of a later safe candidate, and alone it produces the named error (`TestFindSmartctlAsRoot`); not root, the old order wins (`TestFindSmartctl` unchanged).
3. zfs's refusal is not swallowed as "no ZFS" (`TestFindAsRootRefusesAnUnsafeProgram`).
4. The script PATH as root drops user-owned and missing entries and is never empty (`TestCommandEnvFiltersPathAsRoot`).
5. A script whose `#!` interpreter is user-owned is refused as root, passes when not root (`TestInterpreterCheckedAsRoot`), and `#!/usr/bin/env` passes (`TestShebang`).

## Task 1: `internal/agent/rootpath`
**Files:** `rootpath.go` (Check, Guard, ForProcess, UnsafeError), `walk.go` (fake-able walk), `stat_unix.go`, `stat_windows.go`, `fuse_linux.go`, `fuse_other.go`, tests `rootpath_test.go`, `os_unix_test.go`.
- [x] Tests: `TestCheck` (fake fs, table: root chain, user-owned file, user dir on the way, group-writable, other-writable sticky, relative and absolute links, link into a user directory, loop, missing, FIFO), `TestCheckRealSystemShell` (skip unless `/bin/sh`'s chain is root-owned), `TestCheckRefusesATempFile` (non-root), `TestCheckRefusesAFileChownedAway` (root only). Commit `feat(agent): root-only path check for helpers`.

## Task 2: smart
**Files:** `internal/agent/checks/plugins/smart/{lookup.go,smart.go,lookup_test.go}`.
- [x] MacPorts candidates; `locator.safe`; `TestFindSmartctlAsRoot`, `TestSmartctlCandidates` updated. Commit `fix(agent): smart runs only a root-only smartctl as root`.

## Task 3: zfs, proxmox, service
**Files:** `zfs/{lookup.go,zfs.go,lookup_test.go}`, `proxmox/{source.go,proxmox.go,source_test.go}`, `service/darwin.go`.
- [x] `TestFindAsRootRefusesAnUnsafeProgram`, `TestFindAsRootSkipsToASafeProgram`, `TestGetRefusesAnUnsafePvesh`. Commit `fix(agent): zfs, pvesh and launchctl only from root-only paths as root`.

## Task 4: script
**Files:** `script/{env.go,exec.go,checkfiles.go,interpreter.go,script.go}`, tests `env_test.go`, `interpreter_test.go`.
- [x] `TestCommandEnvFiltersPathAsRoot`, `TestShebang`, `TestInterpreterCheckedAsRoot`. Commit `fix(agent): script checks as root get a root-only PATH and interpreter`.

## Task 5: Docs
- [x] Backlog 7.125 → done; `docs/upgrades.md` Security note. Commit `docs: backlog 7.125 done`.
