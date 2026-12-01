# Status pages (v0.5) — design

Status: owner said "bau einfach mal" on 2026-12-01 (build it, no further questions).
The owner made two decisions in the conversation: status pages get **their own
listener port when one is configured, else the main listener serves them**, and the
rollout listener (3.137b) is the model for it. Every other choice below is the
controller's call, marked **(call)**; each records why.

Baseline: architecture spec `2026-09-10-pulsix-architecture-design.md` §12, backlog
rows 5.1–5.9 and the open part of 4.11.

## Intent

An MSP (the owner's own situation) or an organization runs Pulsix for one or more
customers. When something breaks, the customer's people should be able to look up
"is this known, what is affected, when is it back" without a Pulsix account and
without calling. The same page announces planned maintenance ahead of time. The page
shows only what the organization chose to publish, under names it chose. It never
shows hostnames, IPs, metric values or check names.

## Goals

- An organization has any number of status pages. Each one is a public, read-only
  page that people reach without an account.
- A page lists **components**: a host, a monitoring group, or one check on one host.
  Each has a display name the organization picks, an optional one-line description and
  an order, and components can be grouped under section headings.
- Each component shows its current state, 90 days of daily history bars and its uptime
  percentage over those 90 days.
- Public maintenance windows are announced on the pages they are linked to, while
  active and ahead of time.
- Incidents, subscriptions, custom domains and theming follow in later deliveries.

## Non-goals

- A second public UI framework. Public pages are server-rendered HTML with no SPA and
  no JavaScript needed.
- Accounts or logins for page visitors.
- A public API or JSON feed. That is left out for now (see Deliveries).

## Anti-goals (a failure even if it works)

- Any hostname, IP address, tag, metric name, value, check key, item name, rule name or
  internal ID reaching the public HTML, its headers or its error pages. A page that
  does not exist and a page that is not published must answer the same 404.
- A client device that is switched off counting as an outage (backlog 3.57: only
  servers count).
- An outage during maintenance counting against uptime.
- Load on the manager that grows with visitors. Pages are cacheable for 30 s, and the
  history comes from a small pre-aggregated table, never from scanning state history
  on a request.

## Deliveries

1. **5A: pages, components, live state, history, public maintenance.** This delivery
   covers rows 5.1, 5.3, 5.4, 5.5 and 5.7, plus the open part of 4.11. It is built as
   three plans in this order: 5A-1 model, API and admin GUI; 5A-2 public listener,
   rendering and the history roll-up; 5A-3 public maintenance.
2. **5B: incidents** (row 5.6).
3. **5C: subscriptions (5.8), custom domains (5.2), theming (5.9), a JSON summary
   feed.**

This document is the binding design for 5A. For 5B and 5C it records the direction:
the incident model and the public-page slots below are shaped so 5B can add to them
without reworking anything.

## Serving (owner decision plus calls)

- **Listener.** `PULSIX_STATUS_LISTEN` (e.g. `:8446`) serves only the public status
  routes, on a port of its own, with its own TLS (`PULSIX_STATUS_TLS_CERT` and
  `PULSIX_STATUS_TLS_KEY`: both or neither, reloading like the rollout listener's).
  When it is empty, the main listener serves the same routes. This is the owner's
  decision, built after `PULSIX_ROLLOUT_LISTEN` (3.137b); reuse that listener code
  rather than copying it.
- **Addresses (call).** Two ways to reach a page, both always on:
  - **By path:** `/status/<slug>` on whichever listener serves status pages. This needs
    no DNS setup.
  - **By host name:** when `PULSIX_STATUS_DOMAIN` is set (it already exists in config
    and is unused), a request whose Host header is `<slug>.<status domain>` serves that
    page at `/`.

  Why: wildcard DNS and certificates are the operator's job and not always available,
  so the path form must work everywhere.
- **Public URL (call).** `PULSIX_STATUS_PUBLIC_URL` is the base URL shown in the admin
  GUI for path addresses. It falls back to `PULSIX_PUBLIC_URL`, and must be https
  except on loopback, the same rule as the rollout URL. With a status domain set, the
  GUI shows `https://<slug>.<domain>` instead.
- **Slugs (call).** Unique across the whole installation, not per organization,
  because the host-name form has no organization in it. The rules:
  - lowercase letters, digits and hyphens, 3 to 40 characters;
  - starts with a letter;
  - reserved words refused (`www`, `api`, `status`, `admin`, `app`, `mail`).

  A slug can be changed. The old address then stops working: no redirect, because it
  could leak to another organization that later takes the slug.
- **Hardening.** The same as the rollout listener: per-address rate limits, strict
  security headers, a CSP that allows no script, no cookies, and `Cache-Control:
  public, max-age=30`. Add `X-Robots-Tag: noindex` **(call)**: customer status pages
  are often private by obscurity; an indexing toggle comes with theming in 5C.
- **Language (call).** EN and DE, chosen from `Accept-Language`, with a per-page
  default language used when neither matches.
- **Look (call).** A neutral, clean page:
  - page name, then an overall banner ("All systems operational" or the worst state);
  - sections with their components, each with a state badge, the 90 bars and the
    uptime percentage;
  - then maintenance, and a footer reading "Powered by Pulsix" (no version).

  Logo and colours come with 5C. It must read well at phone width and in dark mode
  (`prefers-color-scheme`).

## Model (calls)

- `status_pages`:
  - org, id, slug (unique), name, optional description;
  - `published` (bool, default false);
  - default language (`en` or `de`) and a time zone (IANA name, default UTC) that sets
    the day boundaries of the history;
  - created and updated at.

  It gets the usual RLS pair and audit events.
- `status_page_sections`: page, id, title, position. Optional: a page without sections
  lists its components flat.
- `status_components`:
  - page, id, optional section, display name, optional description, position;
  - target kind `host`, `group` or `check`;
  - target columns: `host_id` for `host`; `group_id` (a monitoring group) for `group`;
    `host_id` plus `check_key` plus `item` for `check` (`item` may be empty: then all
    items of that check on that host).

  The targets use composite foreign keys to hosts and monitoring groups, so a deleted
  host or group removes its components.
- A host or group may be a component on several pages, and more than once on one page
  (pointless but harmless).
- **Only servers (call).** A host component must be a server (`hosts.kind = 'server'`);
  a client is refused with a 422 naming the reason. A group component counts only its
  server members. Why: row 5.5's note.
- **Permissions (call).** Two new permissions:
  - `statuspages.read` from viewer up;
  - `statuspages.write` from operator up, the same bar as `checks.write`.

  Organization tokens and personal tokens follow the existing grant rules. The
  assistant gets no tool in 5A.
- Every new table needs its backup round-trip fixture row. Migrations are additive.

## State of a component (calls)

- Only the existing evaluated states are used. Nothing new is measured.
  - **host:** that host's `check_host_states.state`.
  - **group:** the worst state over its current server members (expanded through
    `checks.Service`'s group expansion, so manual members and exclusions from 4.1
    count). A group with no server members shows "No data".
  - **check:** the worst state over that host's `check_states` tuples for the check key
    (and item, when one is given).
- Public labels:

  | State | Public label | Colour |
  |---|---|---|
  | `ok` | Operational | green |
  | `warn` | Degraded performance | amber |
  | `crit` | Outage | red |
  | `unknown` or nothing evaluated | No data | grey |

  The labels are fixed in 5A; editable labels come with theming.
- **Maintenance.** A component whose target an active maintenance window covers shows
  "Under maintenance" (blue) instead, whatever its state. "Covers" uses the existing
  maintenance target resolution: host, inventory group, monitoring group, org. For a
  group component it applies when every server member is covered; otherwise the
  members under maintenance are left out of the worst state. This applies to internal
  windows too (call): the visitor sees maintenance, not why.
- **Overall banner.** The worst over the page's components, with maintenance ranking
  below outage and degraded and above operational. "No data" components do not darken
  the banner.

## History and uptime (calls)

- **New table `status_component_days`:** component id, day (a date in the page's time
  zone), and seconds spent `ok`, `warn`, `crit`, `nodata` and `maintenance`.
- **The roll-up.** A ticker on the manager, every 60 s, adds the elapsed interval
  (capped at 120 s, so a stopped manager leaves a gap rather than inventing time) to
  each component's bucket for its current state.
  - It uses the same state function as the live page, so history and badge never
    disagree.
  - It runs on one manager instance at a time. Follow how the existing tickers
    coordinate across instances; the plan names the mechanism.
  - It deletes rows older than 90 days itself, independent of the organization's
    retention setting. Why: `check_state_changes` can be kept for less than 90 days
    (00093), and reconstructing a group's history from it is wrong anyway when its
    membership changed.
- **No backfill.** Days before the component existed show as "no data". The bars start
  on the day it was added.
- **A day's bar colour.**
  - red if it had any `crit` time over 60 s;
  - else amber if it had any `warn` over 60 s;
  - else blue if it had only maintenance and ok;
  - else green when it was observed for more than half the day;
  - else grey.

  The tooltip (`title` attribute, no JS) gives the date and the minutes of outage and
  degraded time.
- **Uptime.** `1 − crit / (ok + warn + crit)` over the 90 days, shown with two
  decimals. Maintenance and no-data time are excluded from both sides. With nothing
  observed it shows "—".

## Public maintenance (5A-3, the open part of 4.11)

- **Columns on `maintenance_windows` (additive):** `visibility` (`internal` default,
  `public`), `public_title`, `public_text` (plain text with line breaks; Markdown comes
  with incidents in 5B).
- **Linking.** A new table `maintenance_window_pages` (window, page) links a window to
  the pages it is announced on. A public window needs a public title and at least one
  page.
- **On the page.** "Scheduled maintenance" lists the linked public windows that are
  active or start within the next 14 days, with the start and end in the page's time
  zone, the public title and the text. Recurring windows show their next occurrence
  through the existing calendar expansion. Ended windows disappear from the list. They
  remain visible only as blue time in the bars.
- **Admin.** The maintenance window dialog gets a Visibility section: internal or
  public, the title and text, and the pages.

## Admin GUI (5A-1)

- A **Status pages** entry in the sidebar, visible with `statuspages.read`.
  - **List:** name, address (copyable), published state and component count.
  - **Create:** name, slug (suggested from the name), language, time zone.
- **Page editor:**
  - General: name, description, slug, language, time zone, the Published switch, the
    address, and "Open page".
  - Components: sections, plus components with a target picker (host, monitoring group,
    or a host's check with an optional item), display name, description and order
    (move up and down; drag-and-drop is optional).
  - A small live preview of the state each component would show, using the same API
    data.
- **Host page and monitoring-group page (row 5.4):** a "Status pages" card lists the
  components that point at this host or group (page name and display name). With
  `statuspages.write` it offers "Show on status page…" (pick a page, a display name and
  an optional section) and "Remove".
- EN and DE throughout. Every change is audited.

## API (5A-1)

The routes live under `/api/v1/orgs/{org}/status-pages`:
- CRUD for pages;
- `…/{id}/sections` and `…/{id}/components` (CRUD, plus a reorder endpoint that takes
  the full ordered id list);
- `GET /api/v1/orgs/{org}/status-components?host_id=…|group_id=…` for the cards;
- `GET …/{id}/preview`, returning each component's state as the public page would show
  it (states only, for the editor).

All routes are in OpenAPI and the generated client.

## Builder's freedom

The plan may choose file layout, the exact ticker coordination mechanism, the HTML
structure and the CSS, the rate-limit numbers (start from the rollout listener's), and
whether the public renderer is a new package `internal/statusweb` (suggested, like
`internal/rolloutweb`).

## Left out of 5A (recorded)

- Incidents (5B).
- Subscriptions, custom domains, logo and colours, editable labels, indexing toggle,
  JSON feed (5C).
- Assistant tools.
- A per-component "hide history" switch.

## 5B: incidents (row 5.6) — design

Owner: "dann mal weiter" on 2026-12-01 after 5A shipped, under the standing "bau
einfach mal". Every choice below is the controller's call; the architecture spec §12
gives the frame (an org-level object published to one or more pages, statuses
investigating / identified / monitoring / resolved, timestamped Markdown updates,
optional link to the originating alert, three entry points).

### Model (calls)

- `incidents`: org, id, public title, current status (`investigating`, `identified`,
  `monitoring`, `resolved`), impact (`degraded`, `outage`; set by the author, not
  measured), optional `alert_id` (the alert it was created from; `ON DELETE SET NULL`),
  created/updated/resolved at, created by. RLS pair, audit, backup fixtures.
- `incident_updates`: incident, id, status at the time of the update, Markdown body
  (1–5 000 characters), created at, created by. The first update is written with the
  incident. An update can be edited (typo fixes) and deleted except the first one;
  edits are audited and keep the original time.
- `incident_pages`: incident ↔ page (same org; cascade both ways).
- `incident_components`: incident ↔ component (cascade both ways; a component must be
  on one of the incident's pages — enforced in the service).
- Resolving sets `resolved_at`; reopening (any update with a non-resolved status) clears
  it. A resolved incident is kept; nothing prunes incidents.

### On the public page (calls)

- **Open incidents** (not resolved, linked to this page) sit between the banner and the
  components: title, status, impact colour, affected component names, and every update
  newest first with its status and time in the page's time zone.
- **Banner:** an open incident with impact `outage` makes the banner at least "Outage",
  `degraded` at least "Degraded performance", even when the measurements say ok. The
  measured component states are not changed (call: measured truth and the author's
  statement are shown side by side; a component affected by an open incident gets an
  "Incident" marker next to its badge).
- **Past incidents:** resolved incidents of the last 14 days, collapsed to title,
  impact, resolved time and the updates (no JS: a `<details>` element).
- **Ruling R29 (controller, 5B fix round 2):** the public page shows the newest 10
  updates of each incident, open or past, followed by a line "n earlier updates"
  (EN/DE); only those 10 bodies are read. The admin page keeps showing every update.
  Why: an incident can have 50 updates of 5 000 characters each, and a page lists up
  to 30 incidents.
- **Bars:** a day's tooltip also names the incidents that were open that day on that
  component. The bar colour stays measured (call).
- Markdown: a safe subset rendered server-side — paragraphs, line breaks, `**bold**`,
  `*italic*`, `` `code` ``, `- ` lists, and links whose target is `https:`, `http:` or
  `mailto:` (`rel="nofollow noopener noreferrer"`). Everything else, raw HTML included,
  is shown as escaped text. No new dependency is needed for this subset; a fuzz test pins
  that the output never contains a tag or attribute outside the allow-list. The page
  CSP stays script-free.
- The anti-goals hold: an incident never shows its alert, the alert's host or anything
  internal — only what the author wrote and the components' display names.

### Admin (calls)

- **Incidents** tab in the Status pages area: list (open first, then resolved, newest
  first; filters by page and status), **New incident**, and an incident page with its
  updates, **Post update** (status + Markdown, with a rendered preview from the API so
  the preview matches the public page exactly), edit/delete of updates, and the pages
  and affected components.
- **Entry points:** (1) New incident in the Status pages area; (2) **Create incident**
  on an alert's page — pages and components prefilled with every component that targets
  the alert's host, a group containing it, or a check on it (the author can change
  them), title prefilled empty (call: an alert's text is internal); (3) **Create
  incident** on the host page and in the monitoring group's status pages card, prefilled
  the same way.
- Permissions: `statuspages.read` to see incidents, `statuspages.write` to create,
  update and delete. The alert link is shown only to members who can read alerts.
- EN and DE throughout; every change audited.

### Left out of 5B

Notifying anyone (subscriptions are 5C), incident templates, scheduled/automatic
incidents from alerts, assistant tools, a separate public page per incident, an RSS or
JSON feed.

## 5C: theming, custom domains, subscriptions (rows 5.9, 5.2, 5.8) — design

Owner: "gern weiter im Backlog" on 2026-12-01, under the standing "bau einfach mal".
Every choice below is the controller's call. Built as three plans in this order:
5C-1 theming and the summary feed, 5C-2 custom domains, 5C-3 subscriptions.

### 5C-1: theming, labels, indexing, summary feed (row 5.9)

- **Logo:** an optional image per page, PNG or JPEG only (no SVG: it can carry
  script; WebP left out: controller ruling 5C-1 R1, the standard library has no decoder
  and a third untrusted parser buys little), at most 256 KB and 1 024 × 1 024 px, checked by decoding it on upload and
  re-encoding to PNG so no foreign bytes are served. Stored with the page (bytea), served
  at `/status/<slug>/logo` (and `/logo` on the host forms) with the page's cache
  headers and a content hash in the URL so a new logo is not hidden by caches. Shown in
  the header in place of nothing; the page name stays as the heading beside it, and the
  logo is marked decorative (`alt=""`; 5C-1 fix round 1, concern 4).
- **Accent colour:** one optional hex colour per page for the header band and links.
  The page picks black or white text on it by contrast (WCAG ≥ 4.5:1) and refuses a
  colour that reaches 4.5:1 with neither (cannot occur: every colour reaches 4.5:1 with
  black or white; plan 5C-1 R6). State colours (green/amber/red/blue/grey) stay
  fixed: visitors must read the same colours on every page.
- **Labels:** optional per-page overrides for the five public state labels and the
  "All systems operational" banner, per language (EN, DE), up to 40 characters, plain
  text. Empty means the default.
- **Indexing:** a per-page switch "Let search engines index this page", default off;
  when on, the page drops `X-Robots-Tag: noindex` (the 404 keeps it).
- **Summary feed:** `/status/<slug>/summary.json` (and on the host forms): page name,
  overall state, each component's display name and state, open incidents (title,
  status, impact, last update time) and announced maintenance (title, start, end), same
  limits, cache and 404 rules as the HTML, `Access-Control-Allow-Origin: *` so other
  sites can embed it. The same anti-goals apply: nothing internal, no ids.
- Admin: an **Appearance** section in the page editor with a live preview of the header.

### 5C-2: custom domains (row 5.2)

- A page may have one custom domain (e.g. `status.customer.example`), unique across the
  installation, a plain lower-case DNS name that is not the installation's own public
  host, not under `PULSIX_STATUS_DOMAIN`, and not an IP address. (Plan 5C-2 R2: "unique"
  holds for served domains; pending claims never collide, so no organization can block a
  domain it does not own. R1: A-labels and non-ASCII names are refused, as for slugs.)
- **Verification:** the admin sees a TXT record to create:
  `_pulsix-status.<domain>` with a per-page random token. The manager checks it on
  demand ("Verify now") and every 6 h; only a verified domain is served. Three failed
  checks in a row over at least 24 h mark it unverified again (served no longer), and
  the page editor says so. The check uses the system resolver with a 5 s timeout; tests
  inject the resolver.
- **Serving:** a request whose Host is a verified custom domain serves that page at `/`
  on whichever listener serves status pages. TLS is the operator's: a reverse proxy with
  ACME in front (spec §12), or `PULSIX_STATUS_TLS_CERT/_KEY` with a certificate that
  covers it. The admin page explains both and the CNAME/A record the domain needs to
  point at the operator's status address (shown from `PULSIX_STATUS_PUBLIC_URL`).
- The custom domain never reaches the main listener's SPA or API: on the main listener
  (fallback mode) only the status routes answer for it, everything else is 404. (Plan
  5C-2 R12 and fix round 1, R17: only a domain verified now, or given up within the last 30
  days (fix round 2, R24), changes routing, a claim never verified changes nothing; with `PULSIX_STATUS_LISTEN` set, the main listener
  answers every page host the one 404.)
- Changing or removing the domain stops serving it at once (cache included).

### 5C-3: visitor e-mail subscriptions (row 5.8)

- Per page switch "Visitors can subscribe by e-mail", default off, available only when
  the installation can send mail (instance SMTP set); otherwise the editor says why.
- **Subscribe:** a small form on the public page (the CSP's `form-action` allows only
  the page itself; no cookies, no JavaScript). The answer is always the same ("check
  your inbox") whether the address is new, pending or already confirmed, so the form
  reveals nothing. Per-address and per-IP rate limits; a pending address gets at most
  one confirmation mail per 10 minutes.
- **Double opt-in:** a confirmation mail with a single-use link valid 48 h; unconfirmed
  addresses are deleted after 48 h. Confirming shows a plain confirmation page.
- **What subscribers get:** a mail when an incident on the page is opened, gets an
  update, or is resolved; when public maintenance is announced on the page (linked) or
  changed, and when it starts. Mails carry only public content (title, text, the page's
  name and URL), in the page's language, sent from the instance's sender address.
- **Unsubscribe:** every mail has a one-click link and `List-Unsubscribe` /
  `List-Unsubscribe-Post` headers (RFC 8058); unsubscribing deletes the address.
- **Delivery:** through an outbox with retries, like notification deliveries, at most
  one mail per subscriber per event; a burst of updates within 60 s for the same
  incident is sent as one mail.
- **Admin:** the page editor shows the number of confirmed and pending subscribers and,
  for operators and above, the list with "remove". Addresses are personal data: they
  appear nowhere else, not in the audit meta (the audit records counts and that a
  subscriber was removed), not in logs.
- A page's optional **privacy link** (URL) is shown under the form when set.

### Left out of 5C

Webhook or chat subscriptions, SMS, per-component subscriptions, ACME inside the
manager, a page-level custom CSS, a status widget script.
