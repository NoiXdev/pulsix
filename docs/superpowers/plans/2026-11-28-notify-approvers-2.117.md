# Notify the people who can approve when a run request waits (backlog 2.117) — implementation plan

**Goal:** close backlog row 2.117 (`grep -n "^| 2\.117 " docs/BACKLOG.md`) as the owner decided on 2026-11-28: an organization setting names notification channels (and, as for alert routes, optionally an on-call rotation and a delivery window); a run request that waits for approval is announced there with a link to it, through the existing channel delivery path; no personal mail to each approver.

**Architecture:** a new domain package `internal/requestnotify` owns the setting (service + sqlc store) and the notifier. The notifier is a poller, not a hook inside the request's own transactions: it claims requests that became pending (`run_requests.notified_waiting_at IS NULL`) and requests that closed after an announcement (`notified_closed_at IS NULL`), describes them through the run request service, and queues one event per channel through `notify.Outbox`, whose dispatcher, retries, sealed secrets and delivery log stay as they are. An approval or rejection also asks the notifier directly (`runrequests.DecisionNotifier`) so its follow-up is prompt; both paths claim the same column, so one of them sends. `internal/notify` gains two event kinds, their text in e-mail, chat presets (via `Compose`) and body-template placeholders, and three outbox doors (`EnqueueAt`, `Withdraw`, `ChannelsOf`). REST `GET/PUT /api/v1/orgs/{org}/run-request-notifications`; the SPA shows a card under Notifications → Channels beside the weekly digest.

**Spec:** the backlog row and the owner's decision of 2026-11-28 (channels, schedules and delivery windows as for alerts, a link, no personal mails). Context: 2.116 (spec `docs/superpowers/specs/2026-11-16-assistant-access-design.md`), 2.120, 4.4 (spec `docs/superpowers/specs/2026-10-13-v0.4c-notification-schedules-design.md`), 4.7/4.8.

## Global Constraints
- Layers per `CLAUDE.md`; services depend on interfaces declared beside them; clock injected.
- Tests: `go test -race -timeout 900s ./internal/{notify,requestnotify,runrequests,alertroutes,backup}/...`, `./internal/notify/presets/...`, `./internal/api/...` with `-timeout 1800s -run`; never `go test ./...`, `make test` or `internal/e2e`. Channels are fakes or `httptest`; times never compared exactly (ns vs µs).
- Migration 00146, additive; backup fixture rows for both new tables. sqlc via `PATH=$PATH:~/go/bin make sqlc`, the SPA client via `npm run api:gen`.
- SPA: en + de strings, no data fetching in `web/src/ui`.

## Rulings
- **R1 The setting lives under Notifications, beside the weekly digest,** as its own resource (`run_request_notify_settings` + `run_request_notify_channels`, REST `…/run-request-notifications`), not on Settings → General. — Why: it picks channels, a rotation and a delivery window, exactly the vocabulary of that section; the digest is the same shape (org-wide, a channel list). — Cost if wrong: the card moves; the API stays.
- **R2 `channels.read` reads it, `channels.write` changes it** (as the digest and alert routes), audited `updateRunRequestNotifications`. — Why: it decides where messages go, not who may approve. — Cost if wrong: one permission constant.
- **R3 Channel source: a list of channels plus an optional on-call rotation, which add up** (union, deduplicated; disabled channels skipped). Empty list and no rotation means off; there is no separate switch. The rotation's channel is the one on call at the instant the message is released (`oncall.ChannelAt` at the delivery time). — Why: the owner asked for "one or more channels" and for notification schedules "as for alerts"; a route allows channels *or* a rotation because a fixed list next to a rotation was silently ignored there, which cannot happen when both are read. — Cost if wrong: a stand-in entered after a held message was queued is not consulted (the channel is fixed at queue time).
- **R4 The delivery window is the alert route's** (`alertroutes.Window`: cron of the openings, duration, timezone, validated by the same rules, now exported as `Window.Validate`). A message created while the window is shut is **held**: queued with `next_attempt_at` at the window's next opening, so the existing dispatcher releases it. A window that cannot be evaluated counts as open (alert decision 9). No breakthrough (a request has no severity). — Why: "schedules apply as they do for alerts"; holding in the delivery queue reuses the dispatcher instead of a second ledger. — Cost if wrong: an approver in quiet hours learns of a request in the morning, possibly after it expired (R7 withdraws it then).
- **R5 Follow-ups: approve, reject and expire each send one short message to the channels that were told,** event kind `run_request.closed` ("… approved by Alice", "… rejected by Alice", "… expired"). A channel whose announcement is still held (pending, never attempted, not leased) gets its announcement withdrawn (deleted from the queue) and no follow-up, so a quiet channel stays quiet. — Why: a chat channel should not keep showing a "waiting" message for a decided request; an expiry is the most common end of an ignored request. — Cost if wrong: one extra line per request in each channel.
- **R6 Message content:** kind ("Run request", "Retry request", "Schedule request", "Webhook trigger request", "Schedule review", "Trigger review"), the template's name when it has one, the requester (the assistant token's name, else the person's display name), the number of target hosts for a run or retry (from the run picture; left out when the picture cannot be resolved), the expiry, the decider on a follow-up, and the link `/o/<org>/runs/requests/<id>`. Never the reason (free text an assistant wrote, shown on the page instead), extra vars, overrides or secrets. — Cost if wrong: one line more or less.
- **R7 Delivery semantics are the outbox's: at most once per (request, channel, message), retried by the dispatcher.** The poller claims a request by setting `notified_waiting_at` / `notified_closed_at` before it queues, so a crash in between loses that message rather than sending it twice. The queueing transaction re-reads the request `FOR SHARE` and queues nothing for a request that is no longer pending, so a decision racing an announcement either waits for it (and sees its rows) or wins (and nothing is announced). The direct decision path and the poller's catch-up claim the same column. The catch-up takes rejections at once and approvals only five minutes after the decision, because a failed enqueue puts an approved request back to pending. — Cost if wrong: a lost or stale message, never a second one.
- **R8 Every request kind that waits is announced** (run, retry, schedule, trigger, and the schedule/trigger reviews an assistant's change opens), when it becomes pending: at creation, or when its sync-first wait ends. A review refreshed with a further change sends nothing new. — Why: they are all decided on the same approvals page. — Cost if wrong: reviews could be filtered by kind later.
- **R9 The poller runs every 10 s on every manager;** the claims use `FOR UPDATE SKIP LOCKED`, so several managers are safe. Partial indexes keep both scans on the open rows only. Requests already pending when the release starts are announced once after it (at most their remaining expiry). — Cost if wrong: an announcement up to ~10 s after the request.
- **R10 Rolling upgrade:** an older manager ignores the setting and the two columns: requests it creates are announced by a new manager's poller, decisions it records get their follow-up from the catch-up (rejections at once, approvals after five minutes), but its dispatcher renders the two new event kinds as a test message (its renderer's default) if it claims them. Stop every manager instance before the new version starts, as for the other notification changes. — Cost if wrong: a misleading test message during the upgrade.

## Review Focus
- An announcement is queued once per channel with the link and no reason or vars (`TestNotifierAnnouncesAPendingRequest`, requestnotify, SQL), and a decided request is not announced (`TestNotifierSkipsARequestDecidedMeanwhile`).
- A shut window holds the message until the opening; a decision withdraws it and sends no follow-up there (`TestNotifierHoldsUntilTheWindowOpens`, `TestCloseWithdrawsAHeldAnnouncement`).
- Follow-ups for approve, reject and expire go only to the told channels, once (`TestCloseSendsOneFollowUpPerToldChannel`, `TestCatchUpWaitsForAnApprovalToSettle`).
- Rotation channel at the release instant (`TestDeliveryChannelsAddTheRotationOnCallAtRelease`, unit).
- Settings validation: unknown channel or rotation, bad window, too many channels (`TestSetSettings…`, unit and API `TestRunRequestNotificationsRoutes`).
- Texts: `TestComposeRunRequest`, `TestRenderEmailRunRequest`, the preset golden files, the placeholder JSON check over the new kinds.

## Task 1: notify — kinds, text, outbox doors
**Files:** `internal/notify/{event.go,compose.go,render.go,placeholders.go,outbox.go}`, `internal/notify/notifytest/events.go`, preset golden files (regenerated with `-update`), tests beside each.
- `EventRunRequestWaiting = "run_request.waiting"`, `EventRunRequestClosed = "run_request.closed"`; `Event.Request *RequestSummary{ID, Kind, Status, RequestedBy, ViaToken, Hosts *int, ExpiresAt, DecidedBy}`.
- `Outbox.EnqueueAt(ctx, tx, org, key, ev, channels, at)`, `Outbox.Withdraw(ctx, tx, org, key) (map[uuid.UUID]bool /*attempted*/, error)`, `Outbox.ChannelsOf(ctx, tx, org, key) ([]uuid.UUID, error)`.
- Commit `feat(notify): run request events and outbox doors`.

## Task 2: schema
**Files:** `internal/db/migrations/00146_run_request_notifications.sql`, `internal/db/queries/run_request_notify.sql`, sqlc output, `internal/backup/fixture_test.go`.
- Tables above; `run_requests.notified_waiting_at`, `.notified_closed_at` with partial indexes; the delivery `event_kind` CHECK gains the two kinds. Commit `feat(db): run request notification settings and state`.

## Task 3: requestnotify settings
**Files:** `internal/requestnotify/{settings.go,store_sql.go}` (+ tests), `internal/alertroutes/window.go` (`Window.Validate`).
- `Settings{Channels []ChannelRef; Rotation *RotationRef; Window *alertroutes.Window}`, `Input`, `Service.Get/Set`. Commit `feat(requestnotify): the organization's run request notification setting`.

## Task 4: requestnotify notifier
**Files:** `internal/requestnotify/{notifier.go,window.go,poller.go}` (+ unit tests with fakes, SQL tests).
- `Notifier.Tick(ctx)`, `Notifier.Decided(ctx, org, id)`, `Notifier.Run(ctx)`; ports `Requests` (runrequests service), `Outbox`, `Rotations`. Commit `feat(requestnotify): announce waiting run requests and follow their decision`.

## Task 5: runrequests hook
**Files:** `internal/runrequests/{service.go,approve.go,notify.go}` (+ tests).
- `DecisionNotifier`, `Service.SetNotifier`, `Service.Lookup`. Commit `feat(runrequests): tell the notifier about a decision`.

## Task 6: API and wiring
**Files:** `internal/api/{run_request_notify_handlers.go,…_test.go,deps}`, `internal/api/apitest/apitest.go`, `internal/app/app.go`. Commit `feat(api): run request notification settings`.

## Task 7: SPA
**Files:** `web/src/api/schema.d.ts` (generated), `web/src/api/hooks/useNotifications.ts`, `web/src/features/notifications/{RunRequestNotifyCard.tsx,DeliveryWindowFields.tsx,RouteDialog.tsx,ChannelsPage.tsx}`, i18n en/de, Vitest. Commit `feat(web): run request notifications card`.

## Task 8: Docs
- Backlog 2.117 → done; `docs/upgrades.md` (migration 00146, skew). Commit `docs: backlog 2.117 done`.
