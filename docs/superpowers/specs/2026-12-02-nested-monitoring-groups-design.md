# Nested monitoring groups (backlog 4.1a, 4.1b)

Status: draft for the owner's final read, 2026-12-02. Owner decisions are marked **(owner)**; calls the controller made
are marked **(call)** and can be overruled.

## Intent

Monitoring groups are flat today. The owner wants nesting mainly to **override rules
precisely** and partly to **bring order** to groups **(owner)**. Example: "Linux servers"
warns at 80 % CPU; its child "Linux servers / Build machines" overrides that one rule
with 95 % and inherits everything else.

### Goals

- A group can have an optional parent group, up to 5 levels deep, with no cycles.
- A child inherits everything attached to its ancestors: check definitions, rules,
  maintenance windows, silences, alert routes and status page membership. Its own rules
  and check definitions override its ancestors'.
- Anyone can see where an effective rule or check comes from, what it overrode, and
  where two groups conflict.

### Non-goals

- A stored (materialised) membership table. Membership stays computed on demand.
- Separate check templates (backlog 4.2 stays an idea).
- Inventory groups (3.115) are a different thing and are not touched.
- No change to how host-level and item-level rules beat group rules.

### Anti-goals

- Existing flat installations must behave exactly as before after the upgrade. The only
  visible change for them is the new conflict marker.
- No rule outcome may depend on the order rows happen to come back in.

## Today (for the builder)

The recon is summarised here; the paths are in the repo.

- **The group table.** `monitoring_groups` (00042) holds the name, a selector (a tag
  expression) and a priority. Membership comes from `monitoring_group_hosts` (00147,
  `added`/`excluded`): the selector or `added`, minus `excluded`.
- **The one expansion point** is `checks.Service.expandGroups` (`internal/checks/group_members.go`).
  These all use it:
  - `GroupsForHost` (`checks/groups.go`) and `GroupMembers`;
  - `ResolveForEvaluation` (resolve cache, generation triggers 00143);
  - `EffectiveHost` (`checks/resolver.go`).
- **Check definitions** (`check_definitions`, binding org|group|host) override per key:
  host beats group beats org. Among groups, `checks.Group.beats` picks the higher
  priority, then the older group, then the smaller id.
- **Rules** (`internal/rules/resolve.go`) resolve per tuple: item beats host beats group
  beats org. Among groups, `rules.GroupRank.beats` uses the same order, mirrored on
  purpose because rules never imports checks. Losers are returned as `Shadowed`.
- **What adds up today:**
  - alert routes (4.1c) add up into a union, and there is a per-host route view;
  - maintenance windows and silences (4.11, 4.13) target groups through
    `alerts.GroupMembership`;
  - status page components of kind group show the group's members (5.x);
  - personal notifications reference groups too.
- **The effective-rules API** `GET /orgs/{org}/hosts/{id}/effective-rules` already exists,
  shown in `HostChecksCard` / `EffectiveRulesPanel`.

## Decisions

### Tree and membership

- **Parent** **(owner)**: each group gets an optional `parent_id` in the same org.
  - **(call)** Depth is at most 5 and the tree has no cycles. A group cannot hang under
    itself or under one of its descendants.
- **Membership mode** **(owner, both modes)**: it is set per child that has a parent. A
  top-level group has no mode.
  - `within_parent` (the default when a parent is set, **(call)**): the child's selector
    and its added hosts are filtered to the parent's *direct* members.
  - `independent`: the child's own selector and added hosts decide on their own.
- **A member of a child counts as a member of every ancestor** **(owner)**, in both
  modes. Formally:
  - `direct(G) = (match(G.selector) ∪ added(G)) [∩ direct(parent) if within_parent] − excluded(G) − excluded(any ancestor of G)`
  - `members(G) = direct(G) ∪ ⋃ members(child)` over the children of G.
  - Invariant: `members(child) ⊆ members(parent)`.
- **(call)** An exclusion on a group removes the host from that group's whole branch,
  every descendant included, in both modes. "Not in Customer A" then means not in any
  part of Customer A, and the invariant holds.
- **(call)** "Filtered to the parent's direct members" means the parent's own
  selector, added and excluded hosts, not hosts that reach the parent only through
  another independent child. This keeps the definition free of cycles.

### What a host gets from its groups

- **Adds up:** maintenance windows, silences, alert routes and status page components of
  kind group.
- **Personal notification preferences** (`internal/notifyprefs`) pick one value per
  cell by group priority today. **(call)** They use the same filter-then-rank procedure
  as rules: descendants first, then priority. On a tie, `true` still wins, and no
  conflict flag is shown for them.
- **Probe vantage groups and the fleet group filter** use `members(G)`, so they include
  descendants **(call)**. A parent used as a vantage group therefore gains its
  children's agents. The upgrade notes and the user docs say so.
  - A window, silence or route on a group covers all of `members(G)`, descendants
    included.
  - A status page group component shows the worst state across `members(G)`.
  - **(owner)** A window on "Customer A" applies to "Customer A / Web".
- **Overrides, per rule tuple and per check-definition key:** the rules and check
  definitions bound to the groups the host is in. Check definitions with different keys
  still add up, as they do today.
- **Precedence among the groups that define the same tuple or key** **(call)**:
  0. **Vantage specificity first:** a group rule that names a vantage point beats one
     for every vantage point, as today. The steps below apply within the same
     specificity.
  1. **Descendants override ancestors:** drop every candidate group that has a
     descendant among the candidates.
  2. Among the remaining groups, which are never ancestor and descendant of each other,
     **the higher priority wins**, as today. Depth does not count between branches
     **(call)**.
  3. On equal priority **the older group wins, then the smaller id**, as today, so
     behaviour does not change.
- **The deterministic fallback is flagged as a conflict** when the tied winners hold
  *different* values. Identical values are not a conflict.
  - This is computed as a total, cycle-free procedure. A plain pairwise `beats` would be
    non-transitive: A (priority 10) is the parent of B (priority 0), and C (priority 5)
    is unrelated. The filter-then-rank procedure gives the result C.
  - Both mirrored implementations (`checks` and `rules`) change the same way. Each needs
    a test that pins this example.
- **Switching a rule off** **(owner)**: a *disabled* rule in a descendant group means "no
  rule here". It blocks the same tuple inherited from that group's ancestors, so
  "Linux servers / Build" can have no CPU warning while "Linux servers" warns at 80 %.
  - Between groups that are not ancestor and descendant of each other, a disabled rule
    stays without effect, as today, so flat installations do not change.
  - This makes rules behave like check definitions, where a disabled winner already
    removes the key.
  - The effective-rules view shows "switched off by ‹group›".
- **Host-level and item-level rules** still beat every group, and org-level rules still
  lose to every group.

### Lifecycle

- **(call)** **Deleting a group** moves its children up to its own parent. If it had
  none, they become top level and their mode is cleared.
  - Nothing else is deleted. Rules, check definitions, windows, routes and status
    components bound to the deleted group go away as they do today.
  - A database trigger does the re-parenting, so an older manager's delete during a
    rolling upgrade keeps the tree whole.
- **Changes that bump the resolve generation:** setting or clearing a parent, changing
  the mode, and deleting a group with children. All of these bump it, as selector and
  membership writes do today.
  - `AffectedHostsForGroup` covers the group's subtree and its ancestors, because their
    membership changes too.

### API, assistant and permissions

- Group create and update accept `parent_id` and `membership_mode`.
  - The service refuses a cycle, a depth over 5, a parent from another org, and a mode
    without a parent.
  - Read answers add `parent_id`, `membership_mode`, `depth` and `path`, the list of
    ancestor names.
- The members answer marks each member as `direct` or as coming `via` a named child.
- The effective-rules answer, and the host checks answer for check definitions, gain for
  each value:
  - the origin group's path;
  - what it overrode;
  - a `conflict` list naming the tied groups and their values.
- Assistant (MCP): the group write tools gain the parent and the mode. The read tools
  show the path and the via-membership. The permissions are the ones that exist now
  (`checks.read` / `checks.write`, or `monitoring.write` for assistant tokens).

### GUI

- **The monitoring groups list** becomes an expandable tree. Name, priority and member
  count stay; the member count includes descendants, and a hint shows the direct count.
- **The group dialog** gains "Parent group", which offers only valid parents, and
  "Membership", shown only when a parent is set: *Only hosts of the parent group* or
  *Independent*.
- **The members dialog** shows "via ‹child›" for inherited members.
- **A new "Monitoring groups" card on the host page** lists the host's groups with their
  paths.
- **The effective rules and the host checks card** show the origin path, an
  "overrides ‹group›" hint and a conflict badge. The conflict badge links to the
  competing groups.
- **The rule dialog**, when opened on a group rule, shows the hosts where that rule is in a
  conflict. They come from an on-demand endpoint. **(call)** The rule list carries no
  conflict marker, because that would need every member host resolved on every load.

### Folder groups

**(call)** A parent with an empty selector and no added hosts is a folder. In the dialog,
a child placed under a folder defaults to *Independent*, and *Only hosts of the parent
group* is shown with a hint that it would be empty. The membership formula is unchanged.

## Approaches

1. **Compute along the tree on every request** **(owner picked)**. `expandGroups` builds
   each org's tree once per call, from the groups it already loads, and the resolve cache
   keeps working.
   - Every consumer inherits nesting through the one expansion point.
   - Orgs have few groups, so the walk is cheap.
2. **Store the membership** in a closure or membership table, kept up to date on every
   tag, selector or group change. Reads would be faster, but there is a whole new class
   of staleness bugs. It is only worth it with thousands of groups. Not chosen.

## Data and upgrades

- **One additive migration** (00168 or the next free number):
  - `monitoring_groups.parent_id uuid NULL`, with a composite FK
    `(org_id, parent_id) → (org_id, id)`;
  - `membership_mode text NULL CHECK (membership_mode IN ('within_parent','independent'))`;
  - a CHECK that the mode is null exactly when `parent_id` is null;
  - the re-parenting delete trigger;
  - generation-bump triggers on parent and mode changes;
  - an index on `(org_id, parent_id)`.

  The service guards against cycles and depth over 5 under a per-org lock. A database
  trigger guards as well **(call)**: it is cheap and catches races between managers.
- Backup: a round-trip fixture with a parent and a mode.
- **Version skew:** an older manager ignores `parent_id`, and during a rolling upgrade it
  computes flat membership. Record this in `docs/upgrades.md`. Nothing breaks; a nested
  child just behaves like a flat group on the old replica until it is replaced.

## Left to the builder

- How the tree is passed through `expandGroups` and the resolve bundle.
- The DTO shapes beyond the fields named above.
- Where the conflict computation lives, as long as both mirrors stay in lockstep and are
  tested against one shared table of cases.
- The SPA tree component, reusing the existing table patterns.

## Testing focus

- **The membership formula:**
  - `within_parent` versus `independent`;
  - an exclusion on an ancestor removing a host from an independent child;
  - a host reaching the parent only through a child.
- **Precedence:**
  - the non-transitive example above;
  - a descendant beating a higher-priority ancestor;
  - equal priority with different values flagged, and with equal values not flagged;
  - flat installations unchanged, as a golden test on today's fixtures.
- **Cycles and depth:**
  - refused by the service;
  - refused by the trigger under two concurrent updates.
- **Delete re-parenting:** by the trigger, including a delete by the old code path.
- **Adding up:**
  - a window, silence and route on a parent cover a child's host;
  - a status page group component includes descendants.
- **Resolve generation:** bumped on a parent change, and the affected hosts include the
  subtree and the ancestors.
