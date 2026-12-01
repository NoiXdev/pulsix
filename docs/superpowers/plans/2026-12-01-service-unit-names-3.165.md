# Service check resolves unsuffixed and alias unit names on Linux (backlog 3.165) — implementation plan

**Goal:** on Linux the service check reads `unknown` for `sshd` (no suffix; the seeded default) and for `sshd.service` on Debian/Ubuntu (an alias of `ssh.service`). Both read the unit's real state, reported under the name as configured.

**Architecture:** agent-only. The name and mapping logic moves into a portable `systemd.go` (tested on every platform); `linux.go` keeps only the D-Bus adapter. `service.go` drops duplicate configured names. No manager, migration or protocol change; item keys stay the configured names.

**Spec:** `docs/BACKLOG.md` row 3.165.

**Cause, confirmed in systemd's source** (`src/core/dbus-manager.c`, `method_list_units_by_names`): each requested name that fails `unit_name_is_valid(name, UNIT_NAME_ANY)` is skipped with `continue` (`src/basic/unit-name.c` requires a `.<type>` suffix from `unit_type_table`), and each answer carries `u->id` from `reply_unit_info`, where `u` is `unit_follow_merge()` of the loaded unit (`manager_load_unit`), whose id `unit_load_fragment` sets from the fragment's file name. So `sshd` is skipped and `sshd.service` comes back as `ssh.service`. A valid name that has no unit still gets one answer (`LoadState` `not-found`).

## Global Constraints
- Windows and macOS lookups are unchanged; only the duplicate handling in `Collect` is shared.
- Items keep their configured names. An unknown unit still reads `unknown`.
- A systemd or bus fault still fails the whole batch, as today.

## Rulings
- **R1 Append `.service` unless the name ends in a systemd unit type suffix** (`service`, `socket`, `target`, `device`, `mount`, `automount`, `swap`, `timer`, `path`, `slice`, `scope`, systemd's `unit_type_table`) — any other dot stays part of the name, so `php8.2-fpm` becomes `php8.2-fpm.service` — cost if wrong: a unit type systemd adds later needs its suffix spelled out (it would get `.service` and read `unknown`).
- **R2 Map by order, one name per `ListUnitsByNames` call** — each call carries one name, so its zero or one answer belongs to that name whatever id systemd answers under; no answer reads `unknown`. Rejected: one batched call mapped by position (a name systemd skips shifts every later answer onto the wrong item unless the agent copies systemd's validity rules exactly); `LoadUnit` plus the `Names` property (two calls per name, more code, same result) — cost if wrong: N bus round trips per run instead of one, on one connection; lists are short and the calls local.
- **R3 One lookup per distinct systemd name** — `sshd` and `sshd.service` configured together are asked once and both report the answer under their own spelling — cost if wrong: none beyond a map.
- **R4 A duplicate configured name yields one observation** (`Collect`, all platforms; first occurrence keeps its place), as script and smart already do — cost if wrong: none; two observations for one item were never meaningful.
- **R5 More than one answer for one name is an error** for the whole batch — systemd never does this; failing loudly beats guessing — cost if wrong: a collection error instead of a state.
- **R6 Seed keeps `units: [sshd]`** — `sshd` → `sshd.service` is the unit on RHEL/Fedora and an alias of `ssh.service` on Debian/Ubuntu where that alias is installed; renaming would rename items for existing installs and need a seed migration — cost if wrong: hosts without the `sshd.service` alias still read `unknown` (see report concerns).
- **R7 The units hint in the check form says a name without a suffix means `.service`** (en, de).

## Review Focus
- `sshd` asks for `sshd.service`, reported as `sshd` (`TestSystemdStates/no suffix`).
- Alias answered under its real id is reported under the configured name (`TestSystemdStates/alias`).
- Unknown and skipped names read `unknown` (`TestSystemdStates/not found`, `/skipped by systemd`).
- Mixed list and duplicates (`TestSystemdStates/mixed`, `/same unit two spellings`, `TestServiceCollectDuplicateNameReportsOnce`).
- Suffix detection with dotted names (`TestSystemdUnitName`).
- Adapter: zero, one, many answers (`TestQueryOneUnit`, Linux only).

## Tasks
1. Plan. Commit `docs: plan for backlog 3.165`.
2. `systemd.go` (`systemdUnitName`, `systemdUnit`, `systemdStates`) with `systemd_test.go`; `linux.go` adapter (`queryOneUnit` over a `unitsByNames` seam) with `linux_test.go`; duplicate handling in `service.go` with `service_test.go`. Commit `fix(agent): resolve unsuffixed and alias unit names in the Linux service check`.
3. Units hint (en, de) and `CheckDialog.synthetic.test.tsx`. Commit `fix(web): say that a unit name without a suffix means .service`.
4. Backlog row 3.165 to done. Commit `docs: backlog 3.165 done`.
