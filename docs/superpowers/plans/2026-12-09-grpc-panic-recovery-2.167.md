# Panic recovery for the worker and agent gRPC server (backlog 2.167) — implementation plan

**Goal:** a panic in a worker or agent gRPC handler ends that one call with `codes.Internal` instead of stopping the manager.

**Architecture:** `internal/grpcsrv/recovery.go` holds `recoverUnaryInterceptor`, `recoverStreamInterceptor` and `guard` (for goroutines a handler starts). `newGRPCServer` chains the recovery interceptors before the auth ones. `RunEvents` runs its receive loop and cancel poll under `guard`. `runrequests.NewService` gets `clock.Checked` at its one production call site.

**Spec:** `docs/BACKLOG.md` row 2.167.

## Global Constraints
- No protocol, migration or user-visible change.
- Every changed file stays at or above 80 % statement coverage.

## Rulings
- **R1 Recovery is the first interceptor in both chains** — the outermost interceptor also sees a panic in the auth interceptors' own code (registry lookups, certificate checks), which a handler-only wrapper would miss — cost if wrong: a panic in auth code stops the manager.
- **R2 `RunEvents` guards its two goroutines itself** — they run outside the interceptor chain, so no interceptor can recover them; found when the first stream test crashed the process even with the interceptors in place — cost if wrong: one panicking stream stops the manager.
- **R3 The panic value is logged only for runtime errors (nil map, bounds); any other value is logged by type** — `panic(fmt.Sprintf(...))` may carry a payload or secret; the request is never logged; the stack is — cost if wrong: a less specific log line for a non-runtime panic, the stack still locates it.
- **R4 The caller gets `Internal` with the fixed message "internal error"** — matches how the package already hides store faults.
- **R5 A panic in the cancel poll ends the stream with Internal** rather than silently stopping cancellation, which a worker would never notice.
- **R6 `clock.Checked` is applied in `internal/app` at the `runrequests.NewService` call**, not inside `NewService`, so tests and callers passing a nil clock are unaffected — cost if wrong: another caller could still wire a zero clock.

## Review Focus
- Unary handler panic, payload kept out of reply and log: `TestUnaryPanicIsRecovered`.
- Stream handler panic with a healthy second stream: `TestStreamPanicIsRecoveredAndIsolated`.
- Cancel poll goroutine panic: `TestCancelPollPanicEndsTheStreamWithInternal`.
- Auth interceptor panic, both kinds: `TestPanicInTheAuthInterceptorIsRecovered`, `TestPanicInTheStreamAuthInterceptorIsRecovered`.

## Tasks
1. This plan. Commit `docs: plan for backlog 2.167`.
2. Tests first (see above), watch them crash the test process, then `recovery.go`, the chain in `server.go`, `guard` in `events.go`; `runrequests` clock in `app.go`. Commit `fix(grpcsrv): recover panics in gRPC handlers`.
3. Backlog row. Commit `docs: backlog 2.167 done`.
