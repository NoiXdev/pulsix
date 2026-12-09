# Enrolment, pairing and run request expiries on the manager's clock (backlog 2.165) — implementation plan

**Goal:** every expiry outside auth that the manager writes from its own clock is also checked against that clock, never the database's `now()`. A database host minutes off the manager's (Docker Desktop's VM after sleep, a host without NTP) no longer breaks rollout pairing codes, shortens enrolment tokens or misjudges run request expiry. The step-up check fails closed for a proof dated more than a small tolerance in the future.

**Architecture:**
- `rollout.sql`: `GetOpenRolloutLink`, `LockRolloutLink`, `ConsumeRolloutLinkSlot`, `PreviewRolloutPairing`, `ConsumeRolloutPairing` take `now`. `rollout.Store`'s `OpenLink`, `LockLink`, `ConsumeSlot`, `PreviewPairing`, `ConsumePairing` take `now`; the service passes `s.now()`.
- `agents.sql` `ConsumeAgentEnrollmentUse` and `workers.sql` `MarkWorkerEnrollmentUsed` take `now`. `agents.Store.Claim` and `workers.Store.Enroll` take the `now` the service's own expiry check uses.
- `run_request_notify.sql`: `ClaimRunRequestsToAnnounce`, `ClaimRunRequestsToClose`, `ClaimRunRequestClose`, `LockRunRequestForNotice` take `now`; `requestnotify.NoticeStore`'s four methods take it from `Notifier.now`. `run_requests.sql` `ListOpenChangeReviews` takes `now`; `runrequests.ChangeReviews.OpenChangeReviews` gets it from the resolver's clock (`Sources.Now`, default `time.Now`).
- `auth.Principal.FactorFresh` refuses a proof dated more than `StepUpClockTolerance` (30 s) ahead of `now`.

**Spec:** `docs/BACKLOG.md` row 2.165; pattern of `docs/superpowers/plans/2026-12-08-step-up-manager-clock-2.163.md`.

## Global Constraints
- No migration and no column default change: only query parameters change. No protocol change.
- Nothing new is stored from Go, so no new truncation: a `now` parameter is only compared, and pgx encodes it at microseconds.
- Every changed file stays at or above 80 % statement coverage.

## Rulings
- **R1 Rollout links and pairing codes are judged on the rollout service's clock** — both expiries are written from it (`CreateLink` validates against it, `StartPairing` adds `PairingTTL`), and a 10-minute code breaks outright under a 10-minute skew — cost if wrong: two managers with different clocks disagree on a code's last seconds, as they already do on its `ExpiresAt` display.
- **R2 Agent and worker enrolments pass the service's `now` into the store**, the same instant the Go check (`!now.Before(ExpiresAt)`) uses, so the two checks cannot disagree; the conditional UPDATE stays the single-use guard — cost if wrong: none; the DB check could only shorten the lifetime before.
- **R3 The run request notifier judges expiry and the approval settle on its own clock** (`Notifier.now`): `expires_at` and `decided_at` are written from the run request service's clock, which is `time.Now` in production like the notifier's. One statement still judges selection and the returned status with one instant, so review finding 1 of 2.117 (selection and status from different clocks) stays closed — cost if wrong: a test wiring two different clocks sees them disagree; production wires one.
- **R4 `ListOpenChangeReviews` takes the resolver's clock** through a new `Sources.Now` (nil is `time.Now`) — the resolver has no clock and the picture is read-only, so a field is cheaper than a constructor change — cost if wrong: an open review is listed in a picture for the skew's minutes.
- **R5 Kept on `now()`:** stamps compared only with NULL or shown (`used_at`, `revoked_at`, `approved_at`, `notified_waiting_at`, `notified_closed_at`); `DeleteStaleRolloutPairings` (one-day margin, a skew cannot matter); the personal and status page mail queues' leases and `due_at` (`personal_notify_*`, `status_subscriptions`: written and compared by the database alone; a held summary's `not_before` is the last mail's database-written `due_at` plus the burst window); agent `last_seen`/`config_checked_at` (database alone); `rules.sql` by its own design. The channel outbox was not database-alone: see R9.
- **R6 The jobs reaper's reverse pattern is left out** — `ClaimJob` stamps `claimed_at = now()` and the reaper cuts at the manager's `now - 60 s`, so a manager over a minute ahead may requeue a fresh claim whose stream has not shown life yet; `internal/jobs` is 2.164's area in parallel, so it is named in the row for a follow-up, not fixed here — cost if wrong: the gap stays open until that follow-up.
- **R7 `FactorFresh` fails closed beyond 30 s in the future** (`StepUpClockTolerance`) — synced managers differ by far less, a stepped-back clock or a manager minutes behind the one that stamped the proof no longer stretches the window by the skew; within the tolerance the window stretches by at most 30 s — cost if wrong: on managers more than 30 s apart a fresh proof made on the faster one reads as stale on the slower one until its clock catches up, and the user proves the factor again.
- **R9 (fix round 1) The channel outbox stores its due time as the database's now plus the writer's delay** — `InsertNotificationDelivery` stored the manager's instant, but the claim compares it with the database's now(), which also measures the lease and the retries by design (2.80, durations from the database's clock); judging the claim on the claimer's clock instead would mix with those retries again. So the writer's decision (at once, or a delivery window's opening, both on its clock) becomes `now() + GREATEST(next_attempt_at - created_at, 0)` — cost if wrong: a held message opens at the window's time on the writing manager's clock, not the claimer's.
- **R10 (fix round 1) Enrolment expiry is judged under the row lock** — the service checks on a clock reading inside the locked closure and the store passes the clock (`now func() time.Time`) to the guard, which reads it after the closure; a claim that waited for the lock cannot use a token past its expiry. The guard's reading is at or after the check's, so they can disagree only by refusing — cost if wrong: none.
- **R11 (fix round 1) A nil or zero manager clock is loud** (`internal/clock.Checked` at the clock injections 2.165 relies on: rollout, agents, workers `WithClock`, `requestnotify.NewNotifier`, `runrequests.NewResolver`'s `Sources.Now`) — a zero `now` parameter would make every expiry look live — cost if wrong: a test with a zero fake clock panics.
- **R8 No user-visible change and no upgrade note** — with synced clocks every answer is the same; the installation requirements already ask for synced clocks (noix-docs 68552f5) — cost if wrong: none.

## Review Focus
- A pairing code under a 10-minute skew either way: previewed and exchanged while the manager's clock says live, refused once it says expired (`TestPairingFollowsTheManagerClock`), and a link's expiry on the public page and the device claim (`TestLinkExpiryFollowsTheManagerClock`).
- An agent or worker enrolment whose expiry has passed on the database's clock but not the manager's is still claimable (`TestClaimFollowsTheManagerClock` in agents, `TestEnrollFollowsTheManagerClock` in workers).
- The notifier's announce/close scans and the direct follow-up under skew (`TestNoticeClaimsFollowTheManagerClock`), and open change reviews (`TestOpenChangeReviewsFollowTheManagerClock`).
- A future-dated proof (`TestFactorFreshRefusesAProofFromTheFuture`).

## Tasks
1. This plan. Commit `docs: plan for backlog 2.165`.
2. Rollout: queries, `make sqlc`, `link.go` Store, `store_sql.go`, `pairing.go`, `devices.go`, tests in `internal/rollout/manager_clock_sql_test.go`; adjust `TestSQLPairingCodeExpires`. Commit `fix(rollout): judge links and pairing codes on the manager's clock`.
3. Enrolments: `agents.sql`, `workers.sql`, `make sqlc`, `agents.Store.Claim`, `workers.Store.Enroll`, services, fakes; tests in each package. Commit `fix(agents,workers): check enrolment expiry against the manager's clock`.
4. Run requests: `run_request_notify.sql`, `run_requests.sql`, `make sqlc`, `requestnotify` store and notifier, `runrequests` resolver and store; tests. Commit `fix(runrequests): judge run request expiry on the manager's clock`.
5. `FactorFresh` tolerance, test in `internal/auth/factor_fresh_test.go`. Commit `fix(auth): a step-up proof from the future is not fresh`.
6. Backlog 2.165 done. Commit `docs: backlog 2.165 done`.
