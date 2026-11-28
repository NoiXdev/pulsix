# Pending run requests in the browser tab (backlog 2.148) — implementation plan

**Goal:** close backlog row 2.148 (`grep -nE "^\| 2\.148 " docs/BACKLOG.md`): a person with Pulsix in a background tab sees that something waits for them. The tab title gets the pending run request count as a prefix (`(2) Pulsix`), the tab icon gets a dot for pending requests and a second, differently coloured dot for open alerts; all clear when nothing is pending, on organization switch, on logout and on unmount.

**Architecture:** SPA only. `src/api/hooks/useAlerts.ts` gains `useOpenAlertCount` (the alert list in page mode, reading `total`); `src/features/browsertab/` holds the pure title and icon builders and `useTabAttention`, the hook that writes `document.title` and the SVG icon link and restores both; `src/routes/OrgLayout.tsx` calls it with the open organization's role and the count it already polls. No API, store, migration or stored-data change.

**Spec:** the backlog row and the owner's decisions of 2026-11-28 (approvers only, open organization only, title prefix plus icon dot, reuse the 30 s polled count, alerts get their own marker). Related, not built: 2.117 (notify approvers), 4.44 (browser push).

## Global Constraints
- SPA layering per `CLAUDE.md`: logic in `src/features/browsertab` and `src/routes`; nothing in `src/ui` fetches data or touches the document head.
- TDD; `cd web && npx vitest run <files>`, `npm run lint`, `npx tsc --noEmit`. Tests never fetch a real icon: the icon loader is injected.
- No test leaks a modified `document.title` or icon link: the hook restores on unmount, and `src/test/setup.ts` resets the title and removes icon links after every test as a net.
- Conventional Commits, footer `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.

## Rulings
- **R1 The tab shows the pending count only to roles with `jobs.run`** (`may(role, 'jobs.run')`, operator and up), the permission the approve and reject routes require. — Why: owner decision 1; a viewer reads requests but cannot act on them. The navigation badge beside Runs stays as it is for everyone. — Cost if wrong: one condition in `useTabAttention`'s caller.
- **R2 An "open alert" for the marker is open, unacknowledged and not muted** (not snoozed, not under a maintenance window or monitoring-group silence), any severity, in the open organization only. — Why: that is what still needs someone; an acknowledged alert has an owner, a muted one was deliberately set aside. It is exactly the Alerts page filtered to open / not acknowledged / not muted, so the marker and the page agree. — Cost if wrong: one filter value in `useOpenAlertCount`.
- **R3 No new endpoint: the count is the alert list in page mode** (`state=open&acknowledged=false&muted=false&page=1&per_page=10`, reading `total`). — Why: page mode applies the muted filter in the query and answers an exact total; a dedicated count route would need the same mute resolution and save only ten rows of JSON. — Cost if wrong: a manager without page mode on the alert list answers no total and the marker stays off (a failed or total-less read is treated as zero), never an error on the page.
- **R4 Alerts are gated by `checks.read`**, the alert list's own permission (every member today), and polled every 30 s like the pending count, under the `['alerts', org]` key so acknowledging or snoozing on the Alerts page refreshes it at once. — Why: owner decision 2 and the "same interval, no push" rule. — Cost if wrong: one more request per tab every 30 s.
- **R5 Marker look: two dots on the existing icon.** Pending run requests: an accent-cyan dot top right (the colour of the navigation badge that shows the same number). Open alerts: a crit-red dot bottom right. Each dot has an ink-coloured ring so it reads on light and dark tab strips. — Why: fixed positions mean each dot says the same thing alone or with the other; red is the alert colour everywhere in Pulsix. — Cost if wrong: two constants in `faviconMarks.ts`.
- **R6 The title carries only the pending run request count**; alerts are on the icon only. When both apply the title is `(n) Pulsix` and the icon has both dots. — Why: the title is what screen readers announce; one number stays short and needs no explanation, a second would need words. — Cost if wrong: a screen reader user does not hear about alerts from the tab title; a later change can add a word there.
- **R7 The title is the current `document.title` with an `(n) ` prefix**, and restoring takes off exactly the prefix written for that count, nothing else (fix round 1). — Why: keeps whatever title the page sets (today the static `Pulsix`), even one that itself starts with a number in brackets; the number needs no translation, so there are no new i18n strings. — Cost if wrong: a page that replaces the title while a count shows keeps its own title and loses the count until the next change.
- **R8 Only the SVG icon link is redrawn**, as an SVG data URL that embeds the original icon (fetched once per mount from that link's own `href`) and adds the dots; the PNG links stay untouched. — Why: browsers that use SVG icons prefer it; pointing the PNG links at an SVG could break the icon in a browser that cannot render SVG icons. The CSP already allows `data:` images. — Cost if wrong: a browser that uses the PNG icon shows no dot; the title count still shows.
- **R9 If the original icon cannot be loaded the icon stays unchanged for now**, the title still works; nothing is logged or shown. The failed read is forgotten, so the next change of marks asks again (fix round 1). — Why: a decoration must never stand in the way of the page, and an offline blip must not keep the dot off until a reload.
- **R10 Restore points:** both counts at zero, organization switch (the counts are keyed by organization, so they are undefined until the new one answers and the role check runs against the new organization), logout and leaving the organization routes (`OrgLayout` unmounts). Restoring puts the original `href` and `type` back on the link.

## Review Focus
- A viewer sees the nav badge but no title prefix or request dot (`OrgLayout.test.tsx`: "shows no tab count to a role that cannot approve, while the navigation still shows the badge").
- An operator sees `(3) Pulsix` and the title is restored after unmount (`OrgLayout.test.tsx`: "prefixes the tab title with the pending count for an approver and restores it on unmount").
- The alert count sends open / not acknowledged / not muted in page mode and returns `total` (`useAlerts.test.tsx`: "counts open, unacknowledged, unmuted alerts from the page total").
- Switching to an organization with nothing pending clears title and icon (`useTabAttention.test.tsx`: "restores title and icon when the counts drop to zero").
- Unmount restores the original icon `href`/`type`; a failed icon load leaves the icon alone (`useTabAttention.test.tsx`).
- A late icon load after the counts dropped does not draw a stale dot (`useTabAttention.test.tsx`: "ignores an icon load that finishes after the marks cleared").

## Task 1: Open alert count
**Files:** `web/src/api/hooks/useAlerts.ts`, `web/src/api/hooks/useAlerts.test.tsx` (new).
- [x] `useOpenAlertCount(org, { enabled })` → `number | undefined`, polled at `PENDING_POLL_MS`. Commit `feat(web): count the open alerts that need attention`.

## Task 2: Tab title and icon
**Files:** `web/src/features/browsertab/{tabTitle.ts,faviconMarks.ts,useTabAttention.ts}` and tests; `web/src/test/setup.ts`.
- [x] `withCount(title, n)`, `withoutCount(title)`; `markedIconSvg(original, { requests, alerts })`; `useTabAttention({ pendingRequests, openAlerts }, loadIcon = fetchIcon)`. Commit `feat(web): show pending run requests and open alerts in the browser tab`.

## Task 3: Wire into OrgLayout
**Files:** `web/src/features/browsertab/useOrgTabAttention.ts` (the role gates), `web/src/routes/OrgLayout.tsx`, `web/src/routes/OrgLayout.test.tsx`.
- [x] Role-gated counts (R1, R4) into `useTabAttention`. Commit `feat(web): mark the browser tab for approvers and alert readers`.

## Task 4: Docs
- [x] Backlog 2.148 → done. Commit `docs: backlog 2.148 done`.
