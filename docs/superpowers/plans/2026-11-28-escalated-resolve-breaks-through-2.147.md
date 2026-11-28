# A resolve reaches the person an escalation step woke, through a shut delivery window (backlog 2.147) — implementation plan

**Goal:** once an escalation step of a route has woken somebody about an alert, that route's resolve and acknowledgement events for the alert cross the route's shut delivery window and go out at once, to the channels of the steps that fired and to the route's own channels. Today they are held (`deferred`), and a held event of a closed alert is retired unsent by `ExpireClosedHeld`.

**Architecture:** all in `internal/alertroutes`. `EscalationLedgerForAlert` also reports, per ledger row, whether the step reached a channel when it fired (its own `escalated` event, same alert, same instant, same position, non-empty `channels`). `Store.Told` folds that into `Told`, whose value becomes `ToldRoute{Fired []int; Woke bool}`. `resolution.route` (follow_resolve.go) skips the window gate for an owed event (`owesTheTold`) of a route whose `Woke` is set. No migration, no proto, API or SPA change.

**Spec:** backlog row 2.147 (`grep -n "^| 2.147 " docs/BACKLOG.md`) with the owner's decision of 2026-11-28: option (a), narrowed to routes with a fired escalation step; routes with no fired step keep today's behaviour (held, then retired if the alert closed); option (b) is not wanted. Pattern: 2.146 (commit 1c83ed93, plan `2026-11-27-alert-followups-2.145-2.146-4.43.md`).

## Global Constraints
- Layers per `CLAUDE.md`. Tests: `go test -race -timeout 900s ./internal/alertroutes/...`; never `go test ./...`, `make test` or `internal/e2e`. `golangci-lint run ./internal/alertroutes/...` and `gofmt -s -l` clean.
- sqlc via `PATH=$PATH:~/go/bin make sqlc`; no hand edits of `internal/db/gen`. No migration.
- Injected clocks in tests (`fixedClock`); never compare exact times between Go and Postgres.
- TDD; Conventional Commits, footer `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.

## Rulings
- **R1 "Fired" means the step reached at least one channel when it fired.** A step is claimed (ledger row) whether or not it reaches anybody (`fireStep`: a deleted channel or a rotation naming nobody still advances the ladder and writes an `escalated` event with an empty `channels` list). The owner's intent is that whoever was woken also hears the all-clear; a step that woke nobody gives no reason to cross the window. Read from the step's own `escalated` event (`payload.channels`, "the channels it reached", decision 7), matched on alert, `at = fired_at` (both written from the same `now` in one transaction by `fireStep`, compared inside Postgres) and `payload.position`. — Cost if wrong: a route whose only fired step reached nobody keeps holding its resolve after hours; the route's own channel was paged inside the window and then hears the resolve in the morning, or never if the alert closed (today's behaviour).
- **R2 The audience is unchanged from 2.146.** Breaking through only lifts the window gate; the channels are still the route's own plus every fired step's (reached or not at fire time), resolved at the tick's instant. — Cost if wrong: a fired step that reached nobody then but resolves to a channel now also hears the resolve; that is 2.146's R3 cost.
- **R3 Applies to every kind in `toldEvents`** (closed, acknowledged, ack_voided), the one set 2.145's R1 keys everything off; the owner named resolve and acknowledgement. The mute gate still applies first: a maintenance window or silence holds the event as before, breakthrough is a property of the window gate alone. — Cost if wrong: an ack_voided message after hours to the woken person; it tells them the alert is theirs again, which is what they need.
- **R4 Any fired step, whenever it fired.** The rule does not ask whether the step fired inside or outside the window: an unanswered incident that climbed a rung has woken somebody either way, and they are owed the end of it. — Cost if wrong: an evening resolve to somebody a step paged in the afternoon.
- **R5 A told event already held when the step fires is released.** Held events of an open alert are re-decided on every tick by the catch-up pass at the tick's instant; once the step has fired, the next tick finds the route woken and sends the held event (the escalation pass runs after the event pass, so the release is one tick after the step). Nothing extra is built for it. — Cost if wrong: a stale acknowledgement message (an ack voided before the step fired) reaches the woken person a minute after the step's own page.
- **R6 Mixed versions during a rolling upgrade.** No schema, protocol or stored-data change: the new read uses columns older managers write identically (`alert_escalations`, the `escalated` event). The follower ticks under a per-organization advisory lock, so each tick is decided by one manager: a tick an older manager takes holds the event as before, and if the alert has closed the next tick (either version) retires it unsent, as today. Downgrading restores the old behaviour. An entry under "Behaviour changes to check after an upgrade" in `docs/upgrades.md`. — Cost if wrong: during the roll, a resolve decided by an older manager is lost as it is today.
- **R8 (fix round 1) A step that reached somebody is tied to its own route.** Every chain of a tick fires at the tick's one instant, so two routes that paged in the same tick with the same ladder shape fire the same position at the same instant; matched on alert, instant and position alone, a route whose step reached nobody was counted woken because the other's did. `alerts.EscalatedPayload` gains `route_id` (written by `RecordEscalation` from now on, omitted when zero, not exposed by the API timeline), and the read matches `COALESCE(payload->>'route_id', <ledger route>)`. An older manager writes payloads without the field, during a rolling upgrade as before it, and the fallback matches those on alert, instant and position as in R1. No migration: an additive JSON key. — Cost if wrong: for steps fired by an older manager, the same-instant conflation remains (it errs towards telling).
- **R7 `Told` keeps its name and shape of a route map; its value becomes `ToldRoute{Fired []int; Woke bool}`.** `Told.Routes()` is unchanged; `audienceOf` takes `Fired`. — Cost if wrong: none; internal type.

## Review Focus
- The row's own scenario end to end through the follower: business-hours route without crit breakthrough, pages at 17:55, step 1 fires at 18:10, alert resolves at 18:30; the resolve goes out at 18:30 to the step's and the route's channels (`TestAResolveAfterAStepFiredBreaksThroughTheWindow`, follow_woken_test.go).
- Routes with no fired step keep holding (`TestAResolveWithoutAFiredStepStaysHeld`), and a step that reached nobody does not count (`TestAStepThatReachedNobodyDoesNotBreakThrough`).
- An acknowledgement after a fired step breaks through (`TestAnAcknowledgementAfterAStepFiredBreaksThrough`); an event held before the step fired is released on the next tick (`TestAHeldEventIsReleasedOnceAStepFires`).
- A maintenance window still holds it (`TestMaintenanceStillHoldsAResolveAfterAStepFired`).
- The store read: woke only for a step with a non-empty `escalated` event at its own instant, position and route (`TestToldTiesAWokenStepToItsRoute`, R8; `TestToldReportsWhichRoutesAStepWoke`, escalate_sql_test.go; `TestToldIsScopedToOrganizationAndBase` adapted to `ToldRoute`).

## Task 1: The ledger read reports which steps woke somebody
**Files:** `internal/db/queries/alert_escalations.sql` (+ sqlc), `internal/alertroutes/{escalate_sql.go,escalate_sql_test.go,follow_resolve.go}`.
- Interface: `type ToldRoute struct { Fired []int; Woke bool }`, `type Told map[uuid.UUID]ToldRoute`.
- [ ] Failing store test; query column `woke`; fold. Commit `feat(alertroutes): read which escalation steps reached somebody`.

## Task 2: Owed events of a woken route cross the window
**Files:** `internal/alertroutes/{follow_resolve.go,match.go (comment),follow_woken_test.go (new)}`.
- [ ] Failing follower tests (Review Focus); skip the window gate for `owed && told[rt.ID].Woke`. Commit `feat(alertroutes): tell the person a step woke through a shut window`.

## Task 3: Docs
- [ ] v0.4b spec "Resolution" (2.146 paragraph), `docs/upgrades.md` behaviour change, backlog 2.147 → done; owner confirmations on 3.133a, 3.32, 4.13. Commit `docs: backlog 2.147 done, owner confirmations`.
