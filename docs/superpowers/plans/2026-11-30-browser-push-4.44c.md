# Personal notifications, plan 3: browser push (backlog 4.44c) — implementation plan

**Goal:** plan 3 of the approved spec `docs/superpowers/specs/2026-11-30-personal-notifications-design.md`: the push column of the personal notification matrix. A person turns push on per browser (the browser asks for its permission), sees and removes their browsers, sends a test, and gets a system notification for every cell they want, even with no Pulsix tab open.

**Architecture:**
- `internal/webpush` (new, no database): RFC 8291 message encryption, RFC 8292 VAPID (ES256 JWT) and one `Send` over an injected HTTP client that classifies the push service's answer.
- `internal/browserpush` (new): the installation's VAPID key pair (`push_installation`, sealed with the master key, created once), the person's browsers (`push_subscriptions`), the push service reachability stamps, and the sender the dispatcher and the test use.
- `internal/personalnotify`: the pass fans each notice out a third time (`push`); `writePushes` queues one row per browser of each recipient in `personal_notify_pushes` (the per-person queue and log, bursts as 4.44b's); a `PushDispatcher` mirrors the mail dispatcher (claim, lease, re-checks, backoff); the reaper keeps 30 days.
- Sessions: the revocation queries remove subscriptions in the same statement; a renewal moves them to the new session.
- REST under `/api/v1/auth/me/push…` and `/auth/me/notification-pushes`; SPA: a service worker at `/push-worker.js` scoped to `/push-worker/`, a web app manifest, `features/push` (card, binding on load), the push column on the person's and the defaults pages.

**Spec:** the spec's "Browser push specifics", "Defaults after the upgrade" (push), "Behaviour" (delivery), "Anti-goals", "Left to the builder"; plans 4.44a (R1–R30), 4.44b (R1–R16), 4.44d (R1–R13).

## Global Constraints
- Layers per `CLAUDE.md`; interfaces beside their users; clock and IDs injected; no package state.
- Migration 00159, additive; RLS on every new table; backup fixture rows for every new table; `internal/backup` tests.
- Tests never dial real push services: httptest endpoints; the encryption is pinned by RFC 8291's appendix A vectors. No exact time compares.
- The resolver's precedence is consumed, never edited.
- `go test -race -timeout 900s ./internal/{webpush,browserpush,personalnotify,notifyprefs,auth,accounts,tenancy,backup,db,outbound,config}/...`; `./internal/api/...` with `-timeout 1800s -run`.

## Rulings
- **R1 Web push on the standard library, no new dependency.** `internal/webpush` implements RFC 8291 (aes128gcm, one record, `crypto/ecdh`, `crypto/hkdf`, AES-GCM) and RFC 8292 (ES256 JWT by `crypto/ecdsa`), ~250 lines, pinned by the RFC's test vectors. — Why: Go 1.27's standard library has every primitive (hkdf included); the usual Go library adds a JWT dependency for one signature and is sparsely maintained. — Cost if wrong: owning a stable wire format.
- **R2 The VAPID key pair lives in a singleton table, `push_installation` (id = 1):** the public key in the clear, the private key sealed with the master key (`SealAAD`, AAD `push-vapid:` + the public key), plus the reachability stamps (R12). Every manager runs `Ensure` at start: generate, `INSERT … ON CONFLICT DO NOTHING`, read back — so concurrent first starts converge on one pair. The row travels in backups like `instance_ca`. A key that does not open (another master key) disables push on that manager, logged. — Cost if wrong: after a restore under another master key every browser has to be turned on again.
- **R3 The VAPID `sub` claim is the installation's public URL** (`PULSIX_PUBLIC_URL`'s origin), never a person's address. — Cost if wrong: a push service that insists on `mailto:`.
- **R4 Subscriptions: `push_subscriptions`, one row per browser endpoint (unique)** with the owner, the session that last confirmed it, the browser's `p256dh`/`auth` keys, coarse browser and system names from the User-Agent at registration, created and last-delivered times. No `org_id`: RLS enabled and forced with only the bypass policy, so no organization scope sees a row; every query is keyed by the session's user. Validation: https endpoint up to 1024 bytes, a P-256 point and a 16-byte secret; at most 20 browsers per person (422). — Cost if wrong: one policy.
- **R5 Turning push on takes the browser over:** an endpoint owned by another person is deleted (its queued pushes go with it, cascade) and a new row is inserted for the caller in one transaction; a row is never re-pointed, so nothing queued for the previous person reaches the new one. — Cost if wrong: none.
- **R6 A subscription lives with the sign-in, not with the 12 h session lifetime.** The SPA confirms its browser's subscription on every app load: the caller's own row is bound to the current session; another person's row for that endpoint is deleted (the browser is used by someone else now; the caller is not subscribed by it). A renewal (3.94) moves the rows to the new session. The revocation queries delete in the same statement: `RevokeSession` (sign out, the screen lock's sign-out) that session's rows; `RevokeUserSessionsExcept` (own password change: "sign out other sessions") every row but the kept session's; `RevokeSessionsForUser` (deactivation, password reset, second-factor reset, an administrator ending sessions) all of the person's. A session that merely expires leaves its browser subscribed: push is for people not looking at Pulsix. — Cost if wrong: one query per path.
- **R7 One decision, three kinds.** The pass fans out `push` like `in_app` and `email` (4.44b R3); a queued push makes the person told (4.44b R4). Rows are per browser: `personal_notify_pushes` (queue and log) with the subscription (`ON DELETE CASCADE`) and the membership (`ON DELETE CASCADE`). Bursts per browser and event with 4.44b R5's rule (first at once, then one pending summary, at most one push a minute per browser, organization and event; devices never fold). A recipient without a browser gets no row and is not told by push. — Cost if wrong: a key.
- **R8 The dispatcher is the mail dispatcher's twin:** every 5 s, `FOR UPDATE SKIP LOCKED` with a lease on the database clock, attempts counted at claim, `notify.RetryDelay` up to `notify.MaxAttempts`, a backstop at 20; before every attempt the recipient (`skipped`) and the person's push cell (`cancelled`) are judged again. The claim reads the subscription it is for, so a removed browser has no rows left. — Cost if wrong: two loops to keep in step.
- **R9 Outcomes:** 2xx sent (the browser's `last_delivered_at`); 404/410 the browser is removed (its rows go with it); a transport failure (DNS, connect, TLS, timeout) is retried and stamps the installation unreachable; 429 and 5xx are retried; any other 4xx (bad key, payload) and an address the policy refuses fail at once. — Cost if wrong: a retry more or less.
- **R10 Outbound through `internal/outbound`, stricter than webhooks:** a person, not an administrator, names the endpoint, so private ranges are refused too (`Policy.WithPrivateBlocked`); `PULSIX_NOTIFY_ALLOW_CIDRS` still re-admits. No proxies, no redirects, 10 s. — Cost if wrong: a push service inside a private network needs the allow list.
- **R11 Payload:** JSON `{title, body, url, tag}` — the organization's name, the in-app line or the summary count, a full link into the organization (4.44b's `orgHref`), a tag per organization and event; rendered in the person's language from the mail catalogue, names cleaned of control characters, title ≤ 100 and body ≤ 200 runes. Never values, reasons or output. TTL 24 h; urgency high for critical alerts and approvals, normal otherwise. — Cost if wrong: a field.
- **R12 Reachability is the installation's:** `push_installation.last_ok_at` / `last_unreachable_at`. A transport failure of a delivery or a test stamps unreachable; a success stamps ok (written at most once a minute). The card says "This server cannot reach the browsers' push services" while the latest stamp is the failure. — Cost if wrong: two columns.
- **R13 `PULSIX_PUSH=off`** (`on` by default; booleans and on/off): the push kind is not available (column hidden on all three pages, its cells refused 422), no push is queued or sent, the card is hidden (`GET /auth/me/push` says `enabled: false`) and every other push route answers 404. — Cost if wrong: one flag.
- **R14 The service worker controls no page.** `/push-worker.js`, registered with scope `/push-worker/` (a path no page uses): the SPA's loading, its version watcher (3.95) and its updates are untouched, and it has only `push` and `notificationclick` — no fetch handler, no cache. A click opens the link in a new window (`clients.openWindow`; `navigate` needs a controlled page). — Cost if wrong: one scope string.
- **R15 A web app manifest is added** (`/manifest.json`, none existed; linked from `index.html`): iPhone and iPad offer push only to a web app added to the home screen. — Cost if wrong: a file.
- **R16 The test is synchronous** to every browser of the person (≤ 20), not queued; the answer counts delivered, removed and failed and says whether the push services were unreachable. — Cost if wrong: none.
- **R17 Nothing is written when a browser is turned on:** the installation default already has push on for run requests, devices and critical alerts (4.44a R2's seed), everything else off. — Cost if wrong: a seed.
- **R18 The personal push log** (`GET /auth/me/notification-pushes`, newest 50, the mail log's permission filter) is shown as "Recent push notifications", with the browser each went to; no error text. — Cost if wrong: a card.
- **R19 Defaults pages:** the push column appears when push is available, with a hint like the e-mail one (a push default reaches everyone who turned push on in a browser and has not chosen otherwise). — Cost if wrong: a string.

## Review Focus
- RFC 8291 vectors (`TestEncryptMatchesRFC8291`), VAPID signature verifies with the public key, `sub` is the public URL (`TestVAPIDHeader`).
- Answers classified: 201 sent, 410/404 gone, 429/5xx retry, 400/403 failed, a dial failure unreachable (`TestSendClassifies`).
- One key pair for concurrent managers (`TestEnsureConvergesOnOneKeyPair`), wrong master key refused (`TestEnsureRefusesAKeyThatDoesNotOpen`).
- Takeover deletes and queued pushes go (`TestRegisterTakesTheBrowserOver`); the confirm on load never takes over and drops another person's row (`TestConfirmDropsAnotherPersonsBrowser`).
- Sessions: sign out, sign out others, deactivation, password reset, renewal (`TestRevokeRemovesTheSessionsBrowsers`, auth/accounts/tenancy tests).
- The pass: push only to persons with a browser and an on cell; told by push; bursts per browser; nothing while push is off (`TestPushFollowsTheInAppDecisions`, `TestPushBurstPerBrowser`).
- Dispatcher: sent, gone removes, retry, unreachable stamp, re-checks (`TestPushDispatcher…`).
- Payload holds no values (`TestRenderPushPayload`).
- RLS: subscriptions invisible in an organization scope (`TestPushSubscriptionsAreHiddenFromOrgScopes`); API ownership (`TestPushRoutesAreThePersonsOwn`), off (`TestPushOff`).
- SPA: the worker scope, the card states, the column (`PushCard.test.tsx`, `pushBrowser.test.ts`).

## Task 1: webpush
`internal/webpush/{encrypt.go,vapid.go,send.go}` + tests. Commit `feat(webpush): message encryption, VAPID and sending`.

## Task 2: schema
`internal/db/migrations/00159_browser_push.sql` (`push_installation`, `push_subscriptions`, `personal_notify_pushes`), `internal/db/queries/{browser_push.sql,personal_notify_pushes.sql}`, the revocation queries in `auth.sql`, `accounts.sql`, `tenancy_users.sql`, sqlc, backup fixture, `internal/db/browser_push_test.go`. Commit `feat(db): browser push keys, subscriptions and the personal push queue`.

## Task 3: browserpush
`internal/outbound/policy.go` (`WithPrivateBlocked`), `internal/browserpush/{keys.go,browsers.go,useragent.go,sender.go,store_sql.go}` + tests; `internal/auth/session.go` (`Replace` moves rows). Commit `feat(browserpush): the installation's push keys and the person's browsers`.

## Task 4: the pass and the dispatcher
`internal/personalnotify/{deliver.go,push_write.go,push_text.go,push_dispatch.go,push_sql.go,push_log.go,mail_prefs.go,reaper.go,notifier.go}` + tests. Commit `feat(personalnotify): queue and send browser push`.

## Task 5: config, wiring, API
`internal/config` (`PULSIX_PUSH`), `internal/app/app.go`, `internal/api/push_handlers.go`, `apitest`, tests. Commit `feat(api): browser push routes`.

## Task 6: SPA
`web/public/{push-worker.js,manifest.json}`, `web/index.html`, `web/src/api` (generated, `usePush.ts`), `web/src/features/push/{pushBrowser.ts,PushCard.tsx,RecentPushesCard.tsx,usePushBinding.ts}`, `NotificationsPage.tsx`, `DefaultsMatrix.tsx`, i18n EN/DE, Vitest. Commit `feat(web): browser push settings and the service worker`.

## Task 7: docs
Backlog 4.44c, 4.44 note, `docs/upgrades.md`, compose `.env.example`/README. Commit `docs: backlog 4.44c done`.

## Notes from the build
- R4 detail: the endpoint must be `https`; the migration's CHECK holds the same rule, so no other row can reach the dispatcher.
- R6 detail: the revocation queries delete with a data-modifying CTE (`WITH browsers AS (DELETE …) UPDATE sessions …`), so every caller — logout, the screen lock, the account actions, deactivation — is covered without a code change of its own; only the renewal (`auth.Sessions.Replace`) moves rows in Go.
- R9 detail: a destination the outbound policy refuses, or a redirect, is `webpush.ErrRejected` (the subscription's fault), never the push services' reachability.
- The push payload format (`webpush.Notification`) lives beside the protocol, so the dispatcher and the test send one shape the worker reads.
- `apitest` wires push on by default with `Server.BrowserPush` (a fake push service; `Server.Push` was taken by the agent push recorder) and `WithPushOff()` for the 4.44a/4.44d tests that pin the column hidden.
- The SPA binds its browser's subscription on every organization page load (`features/push/PushBinding`, beside the version watcher) and on the Notifications page; it sends nothing when the browser holds no subscription.

## Fix round 1 (review of 2026-11-30)
- **R20 (F1) No endpoint in errors:** `webpush.Send` drops the URL a `*url.Error` carries and keeps the push host and the cause, so no log line, stored `last_error` or answer names an endpoint. Pinned by `TestSendErrorsNeverCarryTheEndpoint` (unreachable, blocked, redirect, bad URL) and `TestPushFailuresNeverStoreOrLogTheEndpoint` (dispatcher: stored error and log).
- **R21 (F2, coordinator's ruling) Only the browsers' push services.**
  - **Hosts:** endpoints must be https on port 443 at `fcm.googleapis.com`, `*.push.apple.com`, `updates.push.services.mozilla.com` or `*.notify.windows.com`, plus `PULSIX_PUSH_EXTRA_HOSTS`. This is checked at registration and again before every send (`Sender.OnlyTo`).
  - **Rate limit:** turning a browser on and the test are each limited to 10 per minute per person per manager (`ErrRateLimited`, 429).
  - **Notice:** the "cannot reach" notice is the person's own. It is stamped per browser (`push_subscriptions.last_unreachable_at`) and shown while that stamp is newer than the browser's last delivery. The installation stamps are gone, so 00159, still unreleased, is edited rather than amended.
  - Pinned by `TestHostsAllow`, `TestSenderSendsOnlyToPushServices`, `TestRateLimit`, `TestRegisterRefuses`, `TestSenderRecordsOutcomes` and the API's `TestPushLimitsAndThePersonsOwnNotice`.
  - — Cost if wrong: an installation behind its own push service sets `PULSIX_PUSH_EXTRA_HOSTS`.
- **R22 (F3) The worker opens only its own origin:** the URL is resolved against `self.location.origin`, and anything whose `.origin` differs opens the app's root, including `//host`, `/\host`, other hosts, `javascript:` and non-strings. Pinned by `pushWorker.test.ts`, which runs the worker file itself against a fake worker global.
- **R23 (F4) A policy refusal reads "this address is not allowed":** it is `ErrRejected`, never `ErrUnreachable`, so neither the test result nor the notice reports it as unreachable. A redirect is a rejection too. Pinned by `TestSenderTreatsAPolicyRefusalAsRejected`.
- **R24 (F5, coordinator's ruling) Possession of the keys:**
  - An endpoint already stored is refreshed or taken over only when the presented `p256dh` and `auth` equal the stored ones (constant-time compare). Otherwise the answer is `ErrKeysMismatch` (409) and nothing changes.
  - The confirmation on load sends the keys too: it binds or drops a row only on a match.
  - Pinned by `TestRegisterTakesTheBrowserOver`, `TestConfirmDropsAnotherPersonsBrowser` and `TestPushRoutesAreThePersonsOwn`.
- **R25 (F6) Concurrent registration:**
  - The insert is `ON CONFLICT DO NOTHING` with a row count. When a concurrent insert of the same endpoint committed first, the transaction runs once more and finds that row, locked, with the key rule. A second loss answers `ErrConflict` (409).
  - Pinned by `TestConcurrentRegistrationsEndWithOneBrowser`: exactly one row, and its owner was told it succeeded.
- **R26 (F7) Unconfirmed browsers go:** `push_subscriptions.confirmed_at` is set by a turn-on and by every confirmation on load. The personal reaper removes a browser not confirmed for 30 days (`BrowserConfirmKeep`), together with its queued pushes. Pinned by `TestReaperDropsUnconfirmedBrowsers`.
- **R27 (F8, coordinator's ruling) A pair that does not open is replaced:**
  - `EnsureKeys` logs an error, generates a new pair and replaces the stored one only while it is still the old one (`UPDATE … WHERE public_key = old`). In the same transaction it deletes every subscription, since browsers are bound to the old public key. People turn push on again.
  - The CA's sealed key is opened earlier at start, so a manager with a wrong master key fails before it could replace anything.
  - Documented in `docs/upgrades.md` and the compose README. Pinned by `TestEnsureReplacesAKeyThatDoesNotOpen`.
- **R28 (F9) Padding:** the record plaintext is padded with zeros after the delimiter to the next multiple of 256 bytes, never beyond one record. The RFC vectors run without padding. Pinned by `TestPaddingHidesTheLength`.
- **R29 (F10) `aud` is the origin:** lower-case scheme and host, with the port only when it is not the scheme's default. Pinned by `TestAudienceIsTheOrigin`.
- **R30 (F11) No confirmation while push is off:** `PushBinding` reads the push status only when the browser holds a subscription, and confirms only when push is enabled. Pinned by `PushBinding.test.tsx`. Whether iPhone and iPad home-screen apps deliver with the narrow worker scope is open and needs a real-device check (backlog row).

## Fix round 2 (re-review of 2026-11-30)
- **R31 (N1) Host matching is ASCII only:**
  - **The bypass:** `strings.ToLower` folds Unicode look-alikes onto ASCII (İ to i, the Kelvin sign to k), so `fcm.googleapİs.com`, raw or percent-encoded, passed the list while the dialer resolved its punycode name.
  - **The fix:** a host with any byte of 0x80 or above (after URL parsing, which percent-decodes) is refused; only A–Z are lower-cased; pattern entries must be ASCII.
  - Pinned by `TestHostsAllow` (İ, `%C4%B0`, the Kelvin sign, an unlisted `xn--` host) and `TestPushExtraHosts`.
- **R32 (N3) One rule for extra hosts:** config validates `PULSIX_PUSH_EXTRA_HOSTS` with `browserpush.CheckHostPattern`. config is imported by the manager only, so the dependency is harmless.
- **R33 (N2)** `RefreshPushSubscription` keeps or takes `system` by its own argument. Pinned by `TestRefreshKeepsOrTakesTheNames`.
- **R34 (info) Self-healing 409:** when turning push on answers 409 (the server holds the endpoint with other keys), the card unsubscribes, subscribes afresh (a new endpoint and keys) and registers once more, so a person whose endpoint was taken heals it themselves. Pinned by the `PushCard` Vitest case, which fails without the change (checked).
