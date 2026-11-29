# Agent rollout to Windows and Mac clients through a link (backlog 3.137)

Status: approved by the owner, 2026-11-29.

## Intent

A service provider runs Pulsix for customers. Each customer is an organization.
The customer's employees should enrol their own Windows and Mac notebooks and
desktops, without a Pulsix account, without a shell, and without anyone pasting a
token. Today an agent is installed with the command the Agents page prints
(`install.sh`, `install.ps1`). That needs admin rights in a shell and the token
pasted in. It suits servers, not a customer's staff.

The provider creates a **rollout link** in the customer's organization and hands
it to the customer, for example by mail or on the intranet. An employee opens it
and installs the agent with the usual system installer. One click then connects
the device to that organization. Depending on the link's setting, the device
counts at once or waits until someone approves it.

## Goals

1. **Per-member extra permissions.** This is a prerequisite building block,
   built first.
   - A membership keeps its role (viewer, operator, admin, owner) and can carry
     extra permissions on top.
   - The first and only grantable extra permission in this work is
     **`devices.approve`** ("Approve devices").
   - The members page shows a member's extras and lets those with
     `members.manage` set them.
   - Permission checks (`requireOrg`) honour role-or-extra.
   - The design must let later items add further grantable permissions by
     listing them. No custom roles.
2. **Rollout links**, managed on the Agents page by people with `hosts.write`.
   Each link has:
   - a name;
   - an expiry;
   - a device limit;
   - a zone;
   - tags given to every device it enrols (default `rollout=<link name>`);
   - **"Devices need approval"**, on by default;
   - **"Probe other hosts"**, off by default (see Security and owner decision 1).

   A link can be revoked at any time. It shows how many devices it enrolled and
   how many are waiting. Every device it enrols is a **client** host (3.57).
3. **Rollout page.** Opening the link in a browser shows a page with no login.
   - It names the organization the way the provider chose: the link's display
     name, not the internal slug.
   - It detects Windows or macOS and offers the matching signed installer, with
     the other system as a secondary choice.
   - It explains the two steps: install, then connect.
4. **One generic installer per system.** It is the same file for every
   organization and every link and carries no token, so it is signed once at
   release time.
   - **Windows:** an MSI, or a signed bootstrapper.
   - **macOS:** a signed and notarized `.pkg`. If the org's Apple identity
     lacks *Developer ID Installer*, use a notarized DMG with an installer app.
   - It installs the agent as a service in an **unenrolled** state and
     registers a URL handler for `pulsix-agent://`.
5. **Connect.** The page's button **"Connect this device"** opens
   `pulsix-agent://enroll?…`, carrying:
   - the manager's agent address;
   - a one-time pairing code derived from the link.

   The handler hands the request to the agent service. The agent shows a
   confirmation naming the organization (as on the page) and the manager host:
   "Connect this device to <org> at <host>?". On yes, it enrols. The enrolment
   uses the existing token flow, so the agent pins the manager's CA.
6. **Fallback.** The page also shows a **connect string** with a copy button. An
   unenrolled agent serves a loopback-only pairing page (the 3.132 status page's
   listener, on by default only while unenrolled) where it can be pasted. This
   covers a browser or system that blocks the URL handler. *My call (builder
   check):* the string carries the agent address, the CA fingerprint and the
   pairing code, like the URL, so it is not short. A short code would need the
   manager address typed in separately, which is worse for non-technical staff.
7. **Approval.** With "Devices need approval" on, an enrolled device lands in
   **"Waiting for approval"** on the Agents page and is not monitored yet. The
   list shows:
   - the device name;
   - the system;
   - the time;
   - the link it came through.

   People with `devices.approve` (by extra permission) or `hosts.write` (by
   role) approve or reject. Approve makes it a client host. Reject revokes its
   certificate and removes the pending entry.
8. **A separate listener for the rollout page.** This is the owner's decision.
   - **`PULSIX_ROLLOUT_LISTEN`** (off by default) serves only:
     - the rollout page;
     - the installer downloads;
     - the few calls connecting needs.
   - Anything else on that port is 404: no login, no `/api/v1`, no GUI. The
     main GUI can then stay internal while the firewall opens only the rollout
     port and the agent port (8444, already TLS 1.3 with client certificates).
   - **HTTPS is required.** The listener either sits behind the operator's
     reverse proxy or terminates TLS itself with a configured certificate.
   - **`PULSIX_ROLLOUT_PUBLIC_URL`** is the address links are built with.
   - The listener has a per-IP rate limit. An unknown, expired or revoked link
     reveals nothing about which organization it belonged to.
9. **Signing (3.48).** This is a prerequisite.
   - **macOS** uses the NoiXdev org-wide secrets (`MACOS_CERTIFICATE`,
     `MACOS_CERTIFICATE_PASSWORD`, `APPLE_API_KEY`, `APPLE_API_KEY_ID`,
     `APPLE_API_ISSUER`) the same way `macSCP`'s release workflow does.
   - **Windows** waits for the owner's code-signing certificate. Until it
     exists, the rollout page does not offer the Windows installer. The link's
     page says Windows is not available yet.

## Owner decisions (2026-11-28)

1. **Probing needs the user's consent on the device.**
   - An agent enrolled through a link keeps probing off by default. The agent
     enforces this, not the manager, because a foreign manager would simply
     switch a manager-side setting on.
   - When the link allows probing, the pairing request says so, and the agent's
     confirmation dialog adds "This device will also check other hosts on your
     network". Only that yes switches probing on, and the agent records it
     locally.
   - A link without probing never shows the line, and the agent never accepts
     probe assignments.
2. **Without `PULSIX_ROLLOUT_LISTEN`, the main listener serves the rollout
   routes.**
   - Rollout works on a default install.
   - The Agents page says so next to the links and points to the separate
     listener for anyone who keeps the GUI internal.
   - `PULSIX_ROLLOUT_PUBLIC_URL` falls back to `PULSIX_PUBLIC_URL`.
3. **Admin rights on the device are assumed** for the one-time install. The
   docs say so. Where staff cannot elevate, IT deploys the generic installer
   and staff only connect.
4. **Waiting devices are announced** on notification channels, the same way
   run requests are (2.117).
   - An organization picks channels for "devices waiting for approval", and
     optionally a rotation and a delivery window.
   - Messages are batched ("3 devices wait") and carry a link to the waiting
     list.
   - A follow-up goes out once the list is empty again.
5. **Per-member extras apply to sessions and personal tokens.** This is my call,
   and it is security-relevant. Extras apply to the member's signed-in sessions
   and personal tokens. Organization tokens and assistant tokens never carry
   them, and no area grants `devices.approve`.

## Non-goals

- **Linux clients.** They keep the install command.
- **MDM integration** (Intune, Jamf). Possible later; the generic installer
  makes it easy, because an MDM can deploy it plus a pairing code.
- **Custom roles,** or extra permissions beyond `devices.approve`.
- **Self-service for employees beyond connecting.** No account and no view of
  their device in Pulsix.
- **Auto-update of the agent (3.18).**

## Anti-goals (a failure even if it works)

- **A token in a downloadable file.** A leaked installer must enrol nothing.
- **The rollout port as an open door into the manager.** It must serve nothing
  beyond the rollout pages and downloads.
- **Silent enrolment.** A device must never connect to an organization without
  its user confirming in the agent's own dialog. A web page alone must not be
  able to enrol a device.
- **Installer warnings** that teach users to click through security prompts.
  No unsigned installer is offered to end users.

## Security notes

- **What a leaked link can do:** enrol devices into that one organization, up
  to its device limit and before its expiry.
  - With approval on, nothing is monitored until a person approves.
  - The provider sees the waiting devices and revokes the link.
- **A malicious `pulsix-agent://` link** from another website could try to
  point an unenrolled agent at a foreign manager. The mitigations:
  - the agent's confirmation names the manager host and organization;
  - an agent accepts pairing only while **unenrolled**, so an enrolled one
    refuses;
  - devices enrolled through a link do not probe other hosts unless the link
    allows it, so a foreign manager cannot use a tricked device to scan its
    network;
  - the agent never runs remote commands (3.132's statement).
- **The pairing code** is single-use, short-lived (minutes), and bound to the
  link. It is exchanged for the existing enrolment token on the server side, so
  the token never appears in a URL that browsers keep in history.
- **Per-member extras:**
  - extras are audited;
  - an extra never grants more than its own permission;
  - removing a member removes their extras.

## Left to the builder

- The Windows installer technology: an MSI built with WiX or go-msi, or a
  signed bootstrapper.
- The macOS `.pkg` versus DMG choice, depending on the identities present.
- Exactly how the URL handler hands over to the service:
  - a loopback call to the agent with a local secret file readable by the
    logged-in user's session; or
  - the platform's IPC.
- The pairing-code format and lifetime (minutes, single use).
- The data model: link rows with their settings, pending devices, and member
  extras. Migrations must be additive.
- The rollout page's look. It follows the brand and is EN/DE by
  `Accept-Language`.
- Splitting into plans. Suggested order:
  1. per-member extras;
  2. macOS signing (3.48 half);
  3. rollout links, page, separate listener and approval;
  4. unenrolled agent, URL handler and pairing page;
  5. Windows signing once the certificate exists.

## Open questions

Answered by the owner on 2026-11-29: the NoiXdev Apple certificate includes a
**Developer ID Installer** identity, so macOS ships as a signed and notarized
`.pkg`. The five org secrets are available to the `pulsix` repository.

Not blocking. Two things the owner may want to revisit:

- Whether approvers with `devices.approve` see only the waiting list, or also
  the approved devices. *Builder's default:* the waiting list plus read access
  that their role already gives.
- Whether a link's devices should land in a monitoring group automatically.
  *Builder's default:* tags only. A monitoring group with selector
  `rollout = <name>` or `host.kind = client` does the rest.
