# Go coverage catch-up, batch 5 (backlog 7.127) — implementation plan

**Goal:** empty `scripts/coverage/go-legacy.tsv` (webpush `notification.go` 75.0, agent service `linux.go` 78.5, facts `machineuuid_linux.go` 62.5), then about 900–1 000 newly covered statements towards the 95 % global target, in the files with the most uncovered statements.

**Architecture:** test-only, apart from the two seams the legacy files need (R2, R3). Services get unit tests with scripted fakes declared in the test files; handlers go through `internal/api/apitest`; stores through `internal/db/testdb` (`testdb.QueryFailer` for a failure in the middle of a transaction); loops through injected clocks or an already-ended context.

**Spec:** `docs/BACKLOG.md` row 7.127; the batch 1–4 plans (`2026-12-03-coverage-go-batch-{1,2,3,4}-7.127.md`).

## Global Constraints
- No production change beyond R2 and R3. A bug found on the way gets a `t.Skip("bug: …")` test and a backlog row.
- Tests never dial default URLs or real services; no exact Go-vs-Postgres timestamp compares.
- No process-wide state is changed without restoring it (`t.Setenv` only, which restores).
- The legacy list only shrinks; `go-baseline.txt` is raised only to a value the gate prints, never above 95.
- Failure tables assert the wrap prefix; a service that hands its store's error back unchanged is asserted with `errors.Is` on the injected error.

## Rulings
- R1 Targets are ranked by uncovered statements per file from a merged profile of the `rest` group plus `internal/api` (no `internal/e2e`, the gate's exclusions applied), measured on a `git archive` of main 1bc0f770 on macOS without `-race` (statement counts do not depend on it); "after" is measured the same way on the branch — the way batch 4 measured — cost if wrong: a less productive order, and the delta is off by the e2e share.
- R2 webpush `Notification.Payload` drops its unreachable `panic`: `json.Marshal` of four strings never fails (invalid UTF-8 is replaced), so the error is discarded with a comment saying why; behaviour is unchanged for every input — the panic was the file's only uncovered statement and no test can reach it — cost if wrong: an impossible marshal error would yield a nil payload instead of a crash.
- R3 facts `sysMachineUUID` takes its path as a field (`productUUIDPath` by default), the shape `dpkgPVE{path}` beside it already has; the reader's present, missing and unreadable answers are then tested on files the test controls instead of depending on the host's DMI file — cost if wrong: none; the default is pinned by a test.
- R4 Agent service `linux.go` is covered without a production change: a fake D-Bus system bus in the test (`fakebus_linux_test.go`: SASL EXTERNAL, Hello, AddMatch, systemd's ListUnitsByNames) on a unix socket that `DBUS_SYSTEM_BUS_ADDRESS` points at through `t.Setenv`; the real `dbusLister` and go-systemd connection run end to end — cost if wrong: a future godbus that speaks more of the protocol on connect needs the fake extended.
- R5 Linux-built files are measured in a `golang:1.27.4` container (the version CI pins) with the host module cache mounted and `GOPROXY=off` — cost if wrong: none for removals; CI's run decides.

## Review Focus
- The real systemd adapter asks one name at a time, maps an alias back to the name asked and reads a skipped name as unknown: `TestDBusListerAsksSystemdOneNameAtATime` (service, Linux).
- A machine UUID file that exists, is missing, or cannot be read: `TestMachineUUIDReadsTheFile` (facts, Linux).
- A push payload with invalid UTF-8 still encodes: `TestNotificationPayloadReplacesInvalidUTF8` (webpush).

## Tasks
1. Plan. Commit `docs: plan for backlog 7.127 Go batch 5`.
2. Legacy files (R2–R5), list emptied. Commit `test: empty the Go coverage legacy list`.
3. Per package, in ranking order (R1): tests, `golangci-lint`, `gofmt -s`. Commit `test(<pkg>): …`.
4. Re-measure (R1); backlog row 7.127 gets a dated batch-5 note with the global number before and after; `go-baseline.txt` raised only if the gate prints a raise. Commit `docs: 7.127 Go batch 5 note`.
