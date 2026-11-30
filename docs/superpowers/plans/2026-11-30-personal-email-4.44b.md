# Personal notifications, plan 2: e-mail to me (backlog 4.44b) — implementation plan

**Goal:** plan 2 of the approved spec `docs/superpowers/specs/2026-11-30-personal-notifications-design.md`: the e-mail column of the personal notification matrix. A person who turns a cell on gets one short mail per notice (or one summary per burst) at the account's address, through the installation's mail settings, with a footer link to their notification settings; they see their recent mails in their own settings.

**Architecture:**
- The 4.44a pass (`internal/personalnotify`) already decides every notice (mutes, acknowledgements, resolves, permissions). Its fan-out takes the delivery kind as a parameter; the pass fans each notice out once for in app and once for e-mail and writes both in its organization transaction. Mails go to a new table, `personal_notify_mails`, which is the personal mail queue and the personal delivery log at once.
- A mail dispatcher (`personalnotify.MailDispatcher`, every manager, every 5 s) claims due mails, re-checks the recipient, renders the mail in the person's language and sends it through the invitations' mailer (`mail.SMTP` over `setup.Service.LoadSMTP`), with the notification outbox's retry rules.
- `notifyprefs` learns whether a kind is *ready* (e-mail: SMTP configured); the settings document carries it, the SPA shows the e-mail column with a note when it is not.
- REST: `GET /api/v1/auth/me/notification-mails` (the log). SPA: the e-mail column and a "Recent e-mails" card on My account > Notifications.

**Spec:** the spec's "E-mail specifics", "Defaults after the upgrade" (e-mail off), "Behaviour" (delivery: personal log, outbox retry machinery) and "Anti-goals"; plan 1 `docs/superpowers/plans/2026-11-30-personal-notifications-4.44a.md` (R1–R30). Neighbours: the outbox dispatcher (`internal/notify/dispatch.go`, 2.74/2.80), account notices (`internal/accounts/notices.go`, EN/DE mail by locale).

## Global Constraints
- Layers per `CLAUDE.md`; interfaces beside their users; clock and IDs injected; no package state.
- Migration 00157, additive; RLS pair; backup fixture row; `internal/backup` tests.
- Tests use a fake mailer, never SMTP. No exact time compares.
- The resolver's precedence (`notifyprefs/resolve.go`) is consumed, never edited (plan 4 works there in parallel).
- `go test -race -timeout 900s ./internal/{personalnotify,notifyprefs,notify,backup,db}/...`; `./internal/api/...` with `-timeout 1800s -run`.

## Rulings
- **R1 One table, `personal_notify_mails`, is the personal mail queue and the personal delivery log.** A row is one mail: event, summary and count, the structured subject and link (as in-app items), status (`pending`, `sent`, `failed`, `skipped`), attempts, `due_at`, `locked_until`, `last_error`, the subject as sent (`mail_subject`), `created_at`, `finished_at`. Not the organization's `notification_deliveries` (the spec's *my call*: org admins do not see who subscribed), not plan 1's items (another lifecycle: read state vs. send state). The row references the membership `ON DELETE CASCADE` like the items. — Cost if wrong: a table split.
- **R2 The outbox's retry rules, a dispatcher of its own.** Claim `FOR UPDATE SKIP LOCKED` with a lease on the database clock (2.80), attempts counted at claim, at most `notify.MaxAttempts` (6) with the outbox's backoff (now exported as `notify.RetryDelay`: 30 s … 2 h 8 min), a claim backstop at 20 attempts with a fail-stuck sweep, a send cut short by shutdown left to its lease, panics recovered. `notify.Dispatcher` itself is bound to channels and organization deliveries, so it is not reused as a type. — Cost if wrong: two loops to keep in step.
- **R3 One decision, two kinds.** `fanOut` takes the kind; the pass fans each notice (and each resolve) out for `in_app` and for `email`. Mute, acknowledgement, resolve-to-the-told and permission rules are therefore the in-app path's, unchanged. — Cost if wrong: none; it is the same code.
- **R4 "Told" is per person, recorded when a mail is queued.** A person is told about an alert when the pass queues an in-app item or a mail for it, in the same transaction (the 4.44a report's note for plans 2/3). The resolve goes to the told persons per kind whose resolved cell is on. Recording at queuing rather than at SMTP acceptance keeps the resolve reachable while the announcement is still in retry. — Cost if wrong: one all-clear mail after an announcement mail that finally failed.
- **R5 Bursts per (person, organization, event), the in-app key and window (`BurstWindow`, 60 s); device notices never fold (4.44a F3).** A sent mail cannot grow, so: the first mail of a key goes at once (several notices in one pass go at once as one summary); a notice within the window after the key's last mail starts a pending summary due one window after that mail, and every further notice of the key is added to it until it is claimed. At most one mail per minute per person, organization and event. — Cost if wrong: the second notice of a burst arrives up to a minute late.
- **R6 SMTP not configured: shown, said, off.** `notifyprefs.Service` asks a readiness port per kind (e-mail: `mail.SMTP.Configured`); the document's kind carries `ready`. The SPA shows the e-mail column with "E-mail is not set up on this installation" and disables it; the API refuses `on` for a kind that is not ready (422) but takes `off`/`inherit` so a person can clean up. The pass queues no mail while it is not configured (asked once per pass, only when someone wants a mail; a failing read counts as not configured and is logged). A queued mail that finds SMTP gone fails at once. — Cost if wrong: one flag.
- **R7 Permissions again at sending.** Every attempt re-reads the recipient (active account, membership, role, extra permissions); a person who may no longer see the event gets no mail and the row ends `skipped`. Leaving the organization removes the row (cascade). — Cost if wrong: one query per mail.
- **R8 Content (R18 of plan 1, the anti-goals).** Rendered at send in the person's language (`locale.Resolve`: account, installation default, EN). Subject: the in-app line and the organization (`Critical: cpu on web-1 · Acme`); a summary counts (`37 critical alerts in Acme`). Body: the line, the organization, a link `PUBLIC_URL/o/<slug>/<link>` (a link that would leave the organization's pages falls back to its hosts, as the SPA's `itemHref` does), and a footer naming why the mail came with `PUBLIC_URL/account/notifications`. Names only: never values, details, reasons, output or secrets. Plain text. — Cost if wrong: a template.
- **R9 The personal log.** `GET /api/v1/auth/me/notification-mails` (interactive session, the person's own rows only, newest 50): time, subject (as sent; rendered now for a mail not yet sent), status. No error text: an SMTP server's reply is the administrator's business. The reaper drops rows 30 days (`Retention`) after they were created. — Cost if wrong: a field.
- **R10 Defaults stay off.** Plan 1 seeds e-mail off at the installation layer; nothing here turns a cell on, so nobody gets mail after the upgrade without choosing it. — Cost if wrong: surprise mail.
- **R11 Ownership.** The RLS org pair like every 4.44a table (plan 1 R3); the log query is keyed by the session's user, and no route takes another person's id. — Cost if wrong: a policy.

## Review Focus
- No mail unless chosen; no mail while SMTP is not configured (`TestNoMailByDefault`, `TestEmailIsOffByDefault`, `TestNoMailWithoutSMTP`, `TestAKindThatIsNotReadyIsShownButCannotBeTurnedOn`, API `TestNotificationEmailColumn`).
- The same decisions as in app: muted held, acknowledged silent, resolve to the told only; told recorded by a mail alone (`TestMailFollowsTheInAppDecisions`).
- Bursts: one summary, at most one mail per minute per key; a claimed summary takes nothing more; devices never fold (`TestMailBurstFoldsIntoOnePendingSummary`).
- Retries, failure and the permission re-check (`TestMailDispatcherRetriesThenFails`, `TestMailDispatcherSkipsWhoMayNoLongerSee`, `TestMailDispatcherFailsAtOnceWithoutSMTP`).
- No values or details in a mail; EN/DE; footer link; a link cannot leave the organization (`TestRenderMail`, `TestMailDispatcherSends`).
- The log is the person's own and carries no server error text (`TestMailLogIsThePersonsOwn`, API `TestNotificationMailsAreThePersonsOwn`).

## Notes from the build
- R5 detail: the window is measured from the newest mail's due time, capped at now, so a mail waiting in its retry backoff does not push a burst's summary behind it.
- R6 detail: only the person's own write (`SetCell`) refuses on for a kind that is not ready; the org and installation default writers are plan 4's and unchanged.
- The mails' German follows the account notices' formal address ("Sie"); the SPA's informal one is unchanged.
- `apitest` wires the e-mail column with the fake mailer's `Configured` as readiness (`s.Mail.SetConfigured`).

## Fix round 1 (review of 2026-11-30)
- **R12 (F1) The log follows current permissions.** `ListPersonalMails` takes the (organization, event) pairs the person's role or extras allow now (`allowedEvents`, the bell's filter, 4.44a R11); a skipped row never carries a subject (the SPA shows a neutral line). Pinned by `TestMailLogHidesWhatThePersonMayNoLongerSee` (a demoted operator).
- **R13 (F2) The preference is resolved again before every attempt** (`MailPrefsResolver`: `notifyprefs.SQLStore.ForUser` and the host's monitoring groups through the pass's `GroupReader`); a mail no longer wanted ends `cancelled`. 00157, unreleased, gains `host_id` (a summary keeps its first notice's host) and the `cancelled` status. Turning a cell off now stops every mail not yet handed to the mail server, retries included. Pinned by `TestMailDispatcherDropsAMailTheCellNoLongerWants` (person and group layers, a retry).
- **R14 (F3) Names are cleaned** (`unicode.IsControl` → space) before the plain-text body is written. Pinned by `TestRenderMailCannotForgeLines`.
- **R15 (F4) An unreadable readiness shows the kind as not ready** in the document (logged), instead of a 500; `SetCell` still refuses on. Pinned by `TestAKindThatIsNotReadyIsShownButCannotBeTurnedOn`.
- **F5** `TestMailBurstFoldsIntoOnePendingSummary` now sends a second device notice within the window and requires two single mails due now; it fails when `foldable` admits devices (checked).
- **R16 (F6) While not ready only On is locked** in the SPA (`SegmentedOption.disabled`); off and inherit save. Pinned by the NotificationsPage Vitest case.

## Task 1: schema
`internal/db/migrations/00157_personal_notify_mails.sql`, `internal/db/queries/personal_notify_mails.sql`, sqlc, `internal/backup/fixture_test.go`. Commit `feat(db): the personal mail queue and log`.

## Task 2: readiness in notifyprefs
`internal/notifyprefs/service.go` (`Readiness`, `SetReadiness`, `KindInfo.Ready`, `ErrNotReady`) + test. Commit `feat(notifyprefs): a delivery kind can be shown but not ready`.

## Task 3: mails from the pass
`internal/personalnotify/{decide.go (fanOut kind), deliver.go, mail_write.go, notifier.go (SetMail)}` + tests. Commit `feat(personalnotify): queue e-mails from the pass's decisions`.

## Task 4: the mail dispatcher
`internal/notify/dispatch.go` (`RetryDelay`), `internal/personalnotify/{mail_text.go, mail_dispatch.go, mail_sql.go, reaper.go}` + tests; `internal/app/app.go`. Commit `feat(personalnotify): send personal e-mails with retries`.

## Task 5: API
`internal/api/personal_notify_handlers.go` (`ready`, the log route, 422 for not ready), `apitest`, tests. Commit `feat(api): the e-mail column and the personal mail log`.

## Task 6: SPA
`web/src/api` (generated, hook), `features/account/NotificationsPage.tsx`, `features/account/RecentMailsCard.tsx`, i18n EN/DE, Vitest. Commit `feat(web): the e-mail column and recent e-mails`.

## Task 7: docs
Backlog 4.44b, `docs/upgrades.md`. Commit `docs: backlog 4.44b done`.
