/**
 * Convenience aliases onto the generated schema's component types
 * (src/api/schema.d.ts, produced by `npm run api:gen` from the manager's
 * own OpenAPI document — see that script and internal/api/openapi_doc.go).
 * Pages and hooks import from here instead of reaching into
 * `components['schemas'][...]` themselves, so a schema rename only needs
 * fixing in one place.
 */
import type { components } from './schema.d.ts';

export type Host = components['schemas']['HostDTO'];
/** A host as the hosts list and the tag selector answer it: the host plus
 * the number of its live runs. */
export type HostListItem = components['schemas']['HostListItemDTO'];
export type Zone = components['schemas']['ZoneDTO'];
export type Tag = components['schemas']['TagDTO'];
export type Member = components['schemas']['MemberDTO'];
export type PendingInvite = components['schemas']['PendingInviteDTO'];
export type Event = components['schemas']['EventDTO'];
export type Token = components['schemas']['TokenDTO'];
export type Passkey = components['schemas']['PasskeyDTO'];
export type Org = components['schemas']['OrgDTO'];
export type User = components['schemas']['UserStruct'];

export type HostInput = components['schemas']['HostInputBody'];
export type SetupCompleteInput = components['schemas']['SetupCompleteInputBody'];
/** A GUI language the API accepts (users.locale, the instance default). */
export type GuiLocale = components['schemas']['LocaleSettingsBody']['default_locale'];
/** The signed-in user's appearance settings (GET/PUT /auth/me/preferences):
 * density, rows per page and, per list id, the chosen columns. */
export type Preferences = Omit<components['schemas']['PreferencesBody'], '$schema'>;
export type Density = Preferences['density'];
export type PageSize = Preferences['page_size'];

export type InventoryGroupSummary = components['schemas']['GroupSummaryDTO'];
export type InventoryGroup = components['schemas']['GroupDTO'];
export type InventoryMember = components['schemas']['InventoryMemberDTO'];
export type Credential = components['schemas']['CredentialDTO'];
/** A secret of the organization's store (backlog 3.13d): names only, never a value. */
export type OrgSecret = components['schemas']['OrgSecretDTO'];
export type Bastion = components['schemas']['BastionDTO'];
export type HostSSH = components['schemas']['HostSSHDTO'];

export type Repo = components['schemas']['RepoDTO'];
export type Playbook = components['schemas']['PlaybookDTO'];
/** An editor playbook's outline (POST /playbooks/outline): its plays, their
 * tasks, handlers, blocks and roles with line and tags, and the tags used. */
export type PlaybookOutline = components['schemas']['PlaybookOutlineDTO'];
export type OutlinePlay = components['schemas']['PlaybookOutlinePlayDTO'];
export type OutlineEntry = components['schemas']['PlaybookOutlineEntryDTO'];
/** A repository playbook's text as of the last sync, or why there is none
 * (GET /playbooks/{id}/content). */
export type PlaybookContent = Omit<components['schemas']['PlaybookContentOutputBody'], '$schema'>;
export type PlaybookTextLeftOut = NonNullable<PlaybookContent['left_out']>;
/** One playbook a repository's last sync discovered (GET /repos/{id}/playbooks). */
export type DiscoveredPlaybook = components['schemas']['DiscoveredPlaybookDTO'];
/** The body of a playbook's dry run (POST /playbooks/{id}/dry-run). */
export type PlaybookDryRunInput = Omit<components['schemas']['PlaybookDryRunBody'], '$schema'>;
export type Template = components['schemas']['TemplateDTO'];
export type Job = components['schemas']['JobDTO'];
export type JobDetail = components['schemas']['JobDetailDTO'];
export type JobEvent = components['schemas']['JobEventDTO'];
export type JobTemplateSummary = components['schemas']['JobTemplateSummaryDTO'];
export type HostTest = components['schemas']['HostTestDTO'];

export type RepoInput = components['schemas']['RepoCreateInputBody'];
export type TemplateInput = components['schemas']['TemplateCreateInputBody'];

// RepoDefinition is the installation-owned half of a shared repository
// (v0.2f decision 2, features/instance/shared): name, url, branch and subpath,
// read-only inside every organization once projected (RepoDTO's own
// shared_repo_id names the projection). RepoDefinitionInput is the same
// four fields as the body both create and update send — unlike
// RepoInput/RepoUpdateInput there is only one body shape here
// (repoDefinitionBody, internal/api/shared_handlers.go), so one alias
// covers both verbs.
export type RepoDefinition = components['schemas']['RepoDefinitionDTO'];
export type RepoDefinitionInput = components['schemas']['RepoDefinitionBody'];
// What "Make shared" and "Make organization-only" would do (backlog 2.149).
export type SharePreview = components['schemas']['SharePreviewDTO'];
export type UnsharePreview = components['schemas']['UnsharePreviewDTO'];
export type UnshareOrg = components['schemas']['UnshareOrgDTO'];
export type OrgRef = components['schemas']['OrgRefDTO'];

// TemplateDefinition is the same idea as RepoDefinition, for job templates
// (v0.2f Task 6, features/instance/shared): name, the shared repository it
// resolves its playbook against, the playbook's path within that
// repository, limit, extra vars and their schema — read-only inside every
// organization once projected (TemplateDTO's own shared_template_id names
// the projection). One body shape for both verbs here too
// (templateDefinitionBody, internal/api/shared_handlers.go).
export type TemplateDefinition = components['schemas']['TemplateDefinitionDTO'];
export type TemplateDefinitionInput = components['schemas']['TemplateDefinitionBody'];

// RepoUpdateInput/TemplateUpdateInput exist only so REPO_BODY_FIELDS and
// TEMPLATE_BODY_FIELDS (features/repos/validate.ts, features/templates/vars.ts)
// can be keyed off BOTH bodies' fields, not just the Create one: the Create
// and Update schemas are generated separately and are free to diverge, and a
// guard anchored on Create alone would not notice a field added only to
// Update.
export type RepoUpdateInput = components['schemas']['RepoUpdateInputBody'];
export type TemplateUpdateInput = components['schemas']['TemplateUpdateInputBody'];

// A template's variables page (backlog 7.75): what the read says about the
// playbook's variable sources, what is left to review, and a preview of
// what an apply would change.
export type TemplateVariables = components['schemas']['TemplateVariablesDTO'];
export type TemplateVariablesSource = components['schemas']['TemplateVariablesSourceDTO'];
export type TemplateVariablesReview = components['schemas']['TemplateVariablesReviewDTO'];
export type VariablesPreview = components['schemas']['Preview'];
export type VariablesAdded = components['schemas']['Added'];
export type VariablesChange = components['schemas']['Change'];
export type VariablesNote = components['schemas']['Note'];

// VaultIdentity is one labelled vault password as a repository or template
// carries it on the wire (v0.2e design, repos.VaultIdentity /
// templates.VaultCredential): a vault_password credential plus the label
// Ansible's vault_identity_list keys it by. JobVaultIdentity is the same
// pair as a run actually received it, plus from_template — the run detail's
// own answer to "did this one come from the repository or the template"
// (decision 2's template-wins precedence, internal/repos/vault.go's
// ResolveVaultIdentities).
export type VaultIdentity = components['schemas']['VaultIdentityDTO'];
export type JobVaultIdentity = components['schemas']['JobVaultIdentityDTO'];
export type BootstrapInput = components['schemas']['BootstrapInputBody'];
export type AdhocInput = components['schemas']['AdhocInputBody'];

export type Schedule = components['schemas']['ScheduleDTO'];
export type ScheduleRun = components['schemas']['ScheduleRunDTO'];
export type ScheduleInput = components['schemas']['ScheduleBody'];

export type Trigger = components['schemas']['TriggerDTO'];
export type TriggerInput = components['schemas']['TriggerBody'];
export type TriggerDelivery = components['schemas']['TriggerDeliveryDTO'];

export type Agent = components['schemas']['AgentDTO'];
export type AgentToken = components['schemas']['AgentTokenDTO'];

export type Worker = components['schemas']['WorkerDTO'];
export type WorkerEnrollment = components['schemas']['WorkerEnrollmentDTO'];

export type NotifyChannel = components['schemas']['NotifyChannelDTO'];
export type NotifyChannelInput = components['schemas']['NotifyChannelBody'];
export type NotifyDelivery = components['schemas']['NotifyDeliveryDTO'];

export type MaintenanceWindow = components['schemas']['MaintenanceWindowDTO'];
export type MaintenanceWindowInput = components['schemas']['MaintenanceWindowBody'];

export type Rule = components['schemas']['RuleDTO'];
export type RuleInput = components['schemas']['RuleBody'];
// Named RuleFormValue, not RuleForm: features/checks/RuleForm.tsx already
// owns that name for the form-mode editor component.
export type RuleFormValue = components['schemas']['RuleFormDTO'];
export type RuleChecked = components['schemas']['RuleCheckedDTO'];
export type RuleMetric = components['schemas']['RuleMetricDTO'];
export type RuleScope = Rule['scope'];
export type RuleMode = Rule['mode'];

export type ItemDecision = components['schemas']['ItemDecisionDTO'];
export type ItemDecisionInput = components['schemas']['ItemDecisionBody'];
export type ItemDecisionScope = ItemDecision['scope'];
export type ItemDecisionMatchKind = ItemDecision['match_kind'];
export type ItemDecisionVerdict = ItemDecision['decision'];
// POST /item-decisions/preview takes the same ItemDecisionBody shape but
// reads only the fields that decide what a pattern matches — see
// items.Service.Preview's own doc comment (internal/items/service.go) for
// why decision and note play no part in it.
export type ItemDecisionPreviewInput = Omit<ItemDecisionInput, 'decision' | 'note'>;

// Item is GET /hosts/{id}/items' and GET /items' own row: a discovered
// (check_key, item) pair, its effective verdict, and — when one matched —
// the decision that produced it. `decided_by` is set for both an ignore
// AND an overruling watch (review focus 3: "an organization pattern and a
// host watch on the same item"), never only for the ignored case.
export type Item = components['schemas']['ItemDTO'];

export type CalendarEntry = components['schemas']['CalendarEntryDTO'];
export type CalendarWindow = components['schemas']['CalendarWindowDTO'];

export type CheckDefinition = components['schemas']['CheckDefinitionDTO'];
export type CheckDefinitionInput = components['schemas']['CheckDefinitionBody'];
export type CheckPlugin = CheckDefinition['plugin'];
export type CheckBindingKind = CheckDefinition['binding_kind'];

// The check plugins as GET /check-plugins describes them (backlog 3.54):
// where each runs, the parameters its form shows and how each is checked,
// and the kind of every metric it reports.
export type CheckPluginDescriptor = components['schemas']['CheckPluginDTO'];
export type CheckPluginParam = components['schemas']['CheckPluginParamDTO'];
export type CheckPluginMetric = components['schemas']['CheckPluginMetricDTO'];

// CheckDefinitionDef is the installation-owned half of a shared check
// definition (v0.2f Task 7, features/instance/shared): key, plugin, params and
// interval — read-only inside every organization once projected
// (CheckDefinition's own shared_definition_id names the projection). No
// binding, no enabled flag: decision 2 keeps both on the projection for
// check definitions specifically, the OPPOSITE split from
// RepoDefinition/TemplateDefinition above. One body shape for both verbs
// here too (checkDefinitionDefBody, internal/api/shared_handlers.go).
export type CheckDefinitionDef = components['schemas']['CheckDefinitionDefDTO'];
export type CheckDefinitionDefInput = components['schemas']['CheckDefinitionDefBody'];
export type MonitoringGroup = components['schemas']['MonitoringGroupDTO'];
export type MonitoringGroupInput = components['schemas']['MonitoringGroupBody'];
export type MonitoringGroupHost = components['schemas']['GroupHostDTO'];
export type MonitoringGroupMember = components['schemas']['GroupMemberDTO'];
export type HostChecks = components['schemas']['HostChecksOutputBody'];
export type HostCheck = components['schemas']['HostCheckDTO'];
export type HostCheckValue = components['schemas']['HostCheckValueDTO'];
export type MetricPoint = components['schemas']['MetricPointDTO'];
/** Backlog 3.164: one metric across a check's items (GET /hosts/{id}/metrics/items). */
export type MetricItems = components['schemas']['HostMetricItemsOutputBody'];
export type MetricItemSeries = components['schemas']['MetricItemSeriesDTO'];
export type MetricAggregate = 'sum' | 'avg' | 'min' | 'max';
export type MetricItemsMode = 'overlay' | 'aggregate';

export type EffectiveRule = components['schemas']['EffectiveRuleDTO'];
export type GroupRuleRef = components['schemas']['GroupRuleRefDTO'];
export type SwitchedOffRule = components['schemas']['SwitchedOffDTO'];
export type GroupDefinitionRef = components['schemas']['GroupDefinitionRefDTO'];

export type FleetHost = components['schemas']['FleetHostDTO'];
export type FleetTotals = components['schemas']['FleetTotalsDTO'];
export type FleetState = NonNullable<FleetHost['state']>;

// Alert is one episode (v0.4a design, "one episode, one alert"): List's own
// row, already flattened with its Suppression verdict (muted/mute_reason/
// muted_until/mute_window_id) by the server — see alert_handlers.go's own
// toAlertDTO. `severity` is the alert's own tracked current severity, which
// the lifecycle never sets back to "ok" even while the underlying tuple
// reads ok during a flap (decision 6) — it is not the same thing as "what
// the tuple reads right now", which this DTO does not carry at all; v0.4a's
// list only shows severity/peak_severity/open-ness, exactly the three facts
// the design doc's GUI section calls for.
export type Alert = components['schemas']['AlertDTO'];
/** One node's report about a cluster or member alert (backlog 3.133a). */
export type AlertReporter = components['schemas']['AlertReporterDTO'];
export type AlertScope = Alert['scope'];
export type AlertSeverity = NonNullable<Alert['severity']>;
export type AlertCloseReason = NonNullable<Alert['closed_reason']>;
export type AlertMuteReason = NonNullable<Alert['mute_reason']>;
export type AlertAcknowledgeInput = components['schemas']['AlertAcknowledgeInputBody'];
export type AlertSnoozeInput = components['schemas']['AlertSnoozeInputBody'];

// AlertRoute is one alertroutes.Route on the wire (v0.4b design, "API and
// permissions"): which severities and lifecycle events reach which
// notification channels, scoped to the organization, one monitoring group
// or one host. Severities/events/channels carry no enum on the wire
// (alert_route_dto.go's own comment: an unrecognized value stored by a
// future version must still round-trip) — AlertRouteSeverity/
// AlertRouteEventKind below name the closed set the GUI itself offers,
// mirroring internal/alertroutes.routableSeverities and
// internal/alerts.EventKind.
export type AlertRoute = components['schemas']['AlertRouteDTO'];
export type AlertRouteInput = components['schemas']['AlertRouteBody'];
export type AlertRouteScope = NonNullable<AlertRoute['scope']>;
export type AlertRouteSeverity = 'warn' | 'crit' | 'unknown';
export type AlertRouteEventKind = 'opened' | 'severity_raised' | 'acknowledged' | 'ack_voided' | 'snoozed' | 'unsnoozed' | 'closed';
// AlertRouteStep is one rung of a route's escalation ladder (v0.4d,
// AlertRouteStepDTO): the delay counts from the previous rung actually
// firing, never from the alert opening, and exactly one of rotation_id/
// channel_ids is set — alertroutes.Route.ValidateSteps' own rule, StepsEditor
// edits around rather than re-checks (its own doc comment).
export type AlertRouteStep = components['schemas']['AlertRouteStepDTO'];

// AlertDetail is Alert plus its timeline (v0.4a design, "GUI" — "the full
// story of one alert"): GET /alerts/{id}'s own shape, matching
// alerts.Detail (internal/alerts/service.go). `timeline` interleaves the
// alert's own alert_events with the check_state_changes rows inside its
// lifetime, already merged and ordered server-side (mergeTimeline,
// internal/alerts/timeline.go) — the client renders this order, it does
// not recompute it.
export type AlertDetail = components['schemas']['AlertDetailDTO'];
// AlertNotificationHold is "why did nothing arrive" (v0.4c Task 11): absent
// from the wire (`notification_hold` is omitempty) means nothing is held,
// which is why every call site normalizes with `?? ''` rather than passing
// `undefined` through — AlertTimeline's own prop takes the closed set
// including `''`, the same shape closedReason already takes for the same
// reason (AlertCloseReason's own comment, above).
export type AlertNotificationHold = NonNullable<AlertDetail['notification_hold']>;
export type AlertTimelineEntry = components['schemas']['AlertTimelineEntryDTO'];
export type AlertEvent = components['schemas']['AlertEventDTO'];
export type AlertEventKind = AlertEvent['kind'];
export type AlertStateChange = components['schemas']['AlertStateChangeDTO'];
// The tuple state check_state_changes rows carry — unlike AlertSeverity,
// this one DOES include "ok": a state change is the tuple's own
// transition log (internal/rules), which predates alerts and knows
// nothing about a severity floor.
export type AlertTupleState = AlertStateChange['from_state'];

/**
 * The windows GET /hosts/{id}/metrics accepts, and nothing else: the route
 * refuses any other value with a 400 naming these five
 * (internal/api/host_check_handlers.go). The generated schema types
 * `range` as a bare string — huma validates it by hand there so the
 * refusal carries a readable message — so the closed set is spelled out
 * here rather than left to a free-text query parameter the GUI could
 * silently get wrong.
 */
export type MetricRange = '1h' | '24h' | '7d' | '30d' | '90d';

// OncallRotation is one oncall.Rotation on the wire (v0.4c design, "API and
// permissions"): an ordered channel cycle, a period and an anchor (the
// first handover) — see internal/api/oncall_dto.go's own OncallRotationDTO
// comment for why `channels` carries ids rather than names here (the
// rotation's edit screen already has the channel list loaded to resolve
// them against).
export type OncallRotation = components['schemas']['OncallRotationDTO'];
export type OncallRotationInput = components['schemas']['OncallRotationBody'];

// OncallShift is one segment of a rotation's roster (GET .../shifts);
// `channel_name` arrives already resolved (oncall_dto.go's own comment),
// so the roster strip never needs its own channel list to show who is on
// call for an arbitrary shift.
export type OncallShift = components['schemas']['OncallShiftDTO'];

// OncallException is a stand-in: for this span, this channel instead of
// whatever the cycle says.
export type OncallException = components['schemas']['OncallExceptionDTO'];
export type OncallExceptionInput = components['schemas']['OncallExceptionBody'];

export type BackupSettings = components['schemas']['BackupSettingsView'];
export type BackupSettingsInput = components['schemas']['BackupSettingsBody'];
export type BackupList = components['schemas']['BackupListOutputBody'];
export type BackupEntry = components['schemas']['BackupItem'];

/** One account on the Users page (GET /admin/users). */
export type AdminUser = components['schemas']['AdminUserDTO'];
export type AccountState = AdminUser['state'];
/** One account on the account page (GET /admin/users/{userId}). */
export type AdminUserDetail = components['schemas']['AdminUserDetailDTO'];
/** Whether the person was told about an admin action by mail. */
export type AccountNotice = components['schemas']['NoticeOutputBody']['notice'];

/** One organization on the Organizations page (GET /admin/orgs). */
export type AdminOrg = components['schemas']['AdminOrgDTO'];

// Virtualization clusters (backlog 3.133).
export type ClusterSummary = components['schemas']['ClusterSummaryDTO'];
export type ClusterView = components['schemas']['ClusterOutputBody'];
export type ClusterNode = components['schemas']['ClusterNodeDTO'];
export type Guest = components['schemas']['GuestDTO'];
export type VirtStorage = components['schemas']['StorageDTO'];
export type HostVirtualization = components['schemas']['HostVirtOutputBody'];

/** Status pages (plan 5A-1): a page, its address status, its sections and
 * components, a component placed on a page (the host and group cards), and
 * the public state a component shows. */
export type StatusPage = components['schemas']['StatusPageDTO'];
export type StatusAddress = components['schemas']['StatusAddressDTO'];
export type StatusSection = components['schemas']['StatusSectionDTO'];
export type StatusComponent = components['schemas']['StatusComponentDTO'];
export type StatusPlacement = components['schemas']['StatusPlacementDTO'];
export type StatusState = components['schemas']['StatusComponentStateDTO']['state'];
export type StatusComponentInput = Omit<components['schemas']['StatusComponentBody'], '$schema'>;
export type StatusPageInput = Omit<components['schemas']['StatusPageBody'], '$schema'>;
/** A page's appearance and its label overrides (plan 5C-1). */
export type StatusAppearanceInput = Omit<components['schemas']['StatusAppearanceBody'], '$schema'>;
export type StatusLabels = components['schemas']['StatusLabelsDTO'];
/** A page's custom domain claim (plan 5C-2). */
export type StatusDomain = components['schemas']['StatusDomainDTO'];
/** A page's visitor e-mail subscriber, for operators only (plan 5C-3). */
export type StatusSubscriber = components['schemas']['StatusSubscriberDTO'];

/** Incidents on status pages (plan 5B): an incident with its pages,
 * components and updates, and the bodies that write them. */
export type Incident = components['schemas']['IncidentDTO'];
export type IncidentUpdate = components['schemas']['IncidentUpdateDTO'];
export type IncidentStatus = Incident['status'];
export type IncidentImpact = Incident['impact'];
export type IncidentCreateInput = Omit<components['schemas']['IncidentCreateBody'], '$schema'>;
export type IncidentSettingsInput = Omit<components['schemas']['IncidentSettingsBody'], '$schema'>;
/** One assistant tool as the Developer area's catalogue shows it (backlog
 * 2.153), and the catalogue itself (GET /orgs/{org}/assistant/tools). */
export type AssistantTool = components['schemas']['AssistantToolDTO'];
export type AssistantToolCatalogue = components['schemas']['AssistantToolsOutputBody'];
