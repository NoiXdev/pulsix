# Personal notifications: in-app, e-mail and browser push (backlog 4.44, 1.12a)

Status: approved by the owner, 2026-11-30 ("dann los"). The owner proposed the matrix with layers; the controller set the layer shape and the calls marked *my call*.

## Intent

People should hear about what concerns **them** without watching a Pulsix tab. Today only an organization's channels and alert routes notify, which is the team tool. There is no personal path. The bell in the shell (1.12a) has no function, and there is no browser push (4.44).

This work adds one **personal notification matrix**: events down the side, delivery kinds across the top, with layered defaults. Each person decides what reaches them, in their user settings.

Alert routes, rotations, escalation and delivery windows stay as they are. They answer "which team channel hears about an alert". The matrix answers "what reaches me personally".

## The matrix

**Events (rows).** Each event is only offered where the person may see or act on it.

| Event | Who can get it |
|---|---|
| Run request waiting for approval | may approve (`jobs.run`) |
| Device waiting for approval | holds `devices.approve` (3.137) |
| Alert opened or worse: critical | can read alerts (`checks.read`) |
| Alert opened or worse: warning | can read alerts |
| Host or agent unreachable (severity *unknown*) | can read alerts. A row of its own (owner, 2026-11-30: a notification matrix rather than a severity threshold) |
| Alert resolved | can read alerts, and only for alerts the person was told about |
| Run failed (any start) | can read runs (`jobs.read`) |

**Delivery kinds (columns):**
- **In app:** the bell in the shell, with an unread count and a list. This is 1.12a.
- **E-mail:** to the person's account address, through the installation's mail settings.
- **Browser push:** to every browser the person turned it on in.

Later kinds (e.g. a personal chat DM) slot in as columns.

**Layers.** The most specific layer that says something wins.
1. **Installation default**, set by instance admins.
2. **Organization default**, set by org admins as a default for all members. *My call:* this is a default only. Every person may override it; there is no forcing for now, and that could come later as a lock switch.
3. **Person**, across all organizations.
4. **Person × organization.**
5. **Person × monitoring group**, alert rows only. *My call:* the owner proposed "zone → host". Monitoring groups cover that, since they are filled by selector, `host.kind` or by hand (4.1). It also avoids thousands of per-host settings. A host in several groups takes the most specific group by the groups' priority. Ties go to "notify".

A cell is *on*, *off* or *inherit*. The settings page shows the effective value and where it came from.

**Defaults after the upgrade** (owner, 2026-11-30):
- In app: run requests, devices and critical alerts are on.
- Browser push: once a person turns it on, approvals and critical alerts are on.
- E-mail: off. Nobody gets new mail without choosing it.

## Behaviour

- **Muted alerts never notify.** That covers snoozed alerts, silences and maintenance windows (4.13 and 3.77 vantage mutes included).
- **When a mute ends and the alert is still open,** the person is notified as if it had just opened.
- **An acknowledged alert notifies nobody further,** except its resolve, for those who were told about it.
- **"Worse"** means a severity rise (`severity_raised`), not a route's escalation rung.
- **Batching.**
  - A burst becomes one summary per organization and kind. For example, several alerts within one minute become "37 critical alerts in <org>".
  - Run requests and devices batch as in 2.117 and 3.137b.
  - The in-app list keeps the single items under the summary.
- **Permissions are evaluated when sending.** Nobody hears about an organization or object they can no longer see.
- **Delivery.** E-mail and push use the notification outbox's retry machinery, but in a **personal** delivery log, shown in the person's own settings. They are not in the organization's log. *My call:* org admins don't see who subscribed to what.
- **In app.**
  - The bell shows an unread count across the person's organizations, or for the current one; *my call*: the current one, plus a small marker when other organizations have unread items.
  - The list marks items read on open, and has a "mark all read" action.
  - Items are kept 30 days.

## Browser push specifics

- **Settings card.** The card has:
  - "Turn on for this browser", which asks for the browser's permission;
  - a list of the person's browsers (browser, system, added, last delivered), each with *Remove*;
  - "Send a test notification".
- **Content (privacy).** The payload is end-to-end encrypted and minimal: the organization's name, the kind, for alerts the host or cluster name and the check, and a link into Pulsix. It never carries values, reasons or output. *My call:* host and check names are included; leaving them out is a later organization setting.
- **Sessions** (owner, 2026-11-30):
  - Signing out removes that browser's subscription.
  - A second person turning push on in the same browser profile takes the subscription over.
  - Deactivating a user, resetting the password, or "sign out other sessions" removes that person's subscriptions.
- **Keys.** The push key pair (VAPID) is generated at first start, sealed with the master key, carried in backups, and identical for all managers of an installation.
- **Unreachable push services.** A failed test or delivery makes the card say "This server cannot reach the browsers' push services". `PULSIX_PUSH=off` disables push for the installation and hides the column.
- **Limits** (stated in the card and docs): HTTPS only; on iPhone and iPad only when Pulsix is added to the home screen.

## E-mail specifics

- Mail goes to the account's address, using the installation's SMTP settings (the ones invitations use).
- Each mail is short: the same minimal content as a push, plus a link.
- Every mail has a footer link to the person's notification settings.
- When SMTP isn't configured, the column says so and stays off.

## Non-goals

- Push or "e-mail to a person" as a channel in alert routes or rotations.
- Actions inside a notification (approve from the notification).
- Native mobile apps.
- Forced organization settings. This could come later as a lock per cell.

## Anti-goals

- No secrets, values, output or reasons in any personal notification.
- No notification about something the person can no longer see.
- No silent failure: a delivery kind that cannot work says so in the settings.
- No surprise e-mail after the upgrade.

## Left to the builder

- **The data model.** One preference table keyed by layer: installation, org, user, user×org, user×group. Plus the in-app items, push subscriptions and the personal delivery log. All of it additive.
- **The resolution code.** It must be one place, and cached per request or tick.
- **The service worker's scope.** It must not break the SPA's version and update behaviour (3.83).
- **The web push library or implementation** (RFC 8291/8292).
- **The split into plans.** Suggested order:
  1. matrix model, resolution and settings UI, with in-app (the bell, 1.12a);
  2. e-mail to me;
  3. browser push;
  4. org defaults UI and the installation defaults UI.
- **Public docs.** They must not name the push protocol or the vendors' services beyond what a person needs to allow notifications.
