// The run view routes (spec §7 run view, backlog 2.12): the list and
// detail of an organization's runs, the events a run streamed (poll
// fallback), the run/cancel/retry actions and the live SSE stream. Every
// route resolves its scope through requireOrg — reads gated on
// tenancy.PermJobsRead, writes on tenancy.PermJobsRun, the same shape
// every other org-scoped resource in this package uses — and is mounted
// on the bearer-enabled *huma.Group in api.go.
//
// Snapshot safety (the brief's own rule): none of these responses ever
// carries a job's stored payload, a revealed credential or the revealed
// inventory — the claim snapshot exists only at claim time inside the
// mTLS claim response, and the DTOs below simply have no field for any of
// it. The run detail shows the template's NAME only (never its extra
// vars, which is where Task 7's secret masking would otherwise be
// needed), the actor's display name, the worker's name and the sibling
// jobs of the same run group.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/jobs"
	"github.com/noixdev/pulsix/internal/playbooks"
	"github.com/noixdev/pulsix/internal/repos"
	"github.com/noixdev/pulsix/internal/templates"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// jobDTO is the wire shape of one job, the form the list and every
// action's response carry. It is deliberately the display-minimal half:
// no payload, no stats.
type jobDTO struct {
	ID         string     `json:"id"`
	ZoneID     string     `json:"zone_id"`
	Kind       string     `json:"kind" enum:"run,adhoc,connection_test,bootstrap,rotate_key,revoke_key,sync_repo"`
	Status     string     `json:"status" enum:"queued,claimed,running,cancelling,succeeded,failed,cancelled,error"`
	TemplateID string     `json:"template_id,omitempty"`
	RunGroupID string     `json:"run_group_id"`
	Trigger    string     `json:"trigger" enum:"manual,schedule,webhook,system,chain"`
	TriggerRef string     `json:"trigger_ref,omitempty" doc:"The schedule or webhook trigger that started the job"`
	CheckMode  bool       `json:"check_mode" doc:"A dry run: the play ran in check mode"`
	DryRun     *dryRunDTO `json:"dry_run,omitempty" doc:"A dry run's options; absent for every other job"`
	CreatedAt  time.Time  `json:"created_at"`

	WithdrawnAtClaim bool   `json:"withdrawn_at_claim" doc:"The job was refused at its first claim because its run's approval was withdrawn; it ran nothing. Its status is still error"`
	PinnedCommit     string `json:"pinned_commit,omitempty" doc:"The commit the run checks out instead of its repository's branch tip: the commit the person who approved its run request saw. Absent for a run of the branch tip"`
	HostCount        int    `json:"host_count,omitempty" doc:"How many hosts the job targets; absent when none"`
}

func toJobDTO(j jobs.Job) jobDTO {
	out := jobDTO{
		ID: j.ID.String(), ZoneID: j.ZoneID.String(), Kind: string(j.Kind),
		Status: string(j.Status), RunGroupID: j.RunGroupID.String(),
		Trigger: j.Trigger, CheckMode: j.CheckMode, DryRun: toDryRunDTO(j.DryRun), CreatedAt: j.CreatedAt,
		WithdrawnAtClaim: j.WithdrawnAtClaim(), PinnedCommit: j.PinnedCommit, HostCount: len(j.HostIDs),
	}
	if j.TemplateID != nil {
		out.TemplateID = j.TemplateID.String()
	}
	if j.TriggerRef != nil {
		out.TriggerRef = j.TriggerRef.String()
	}
	return out
}

// jobTemplateSummaryDTO names the template a run came from. A deleted
// template (the job's dangling template_id — templates are deleted
// freely and runs outlive them) reads as "(deleted)".
type jobTemplateSummaryDTO struct {
	ID   string `json:"id"`
	Name string `json:"name" doc:"(deleted) when the template no longer exists"`
}

// jobGroupMemberDTO is one sibling of the run group the detail response's
// group field lists, so the UI can show a grouped run.
type jobGroupMemberDTO struct {
	ID     string `json:"id"`
	ZoneID string `json:"zone_id"`
	Status string `json:"status" enum:"queued,claimed,running,cancelling,succeeded,failed,cancelled,error"`

	WithdrawnAtClaim bool `json:"withdrawn_at_claim" doc:"The sibling was refused at its first claim because its run's approval was withdrawn"`
}

// jobDetailDTO is the run view's own record: the job plus everything the
// run view renders — stats, the terminal error, the template summary,
// the actor and worker display names, the targeted host ids and the
// sibling jobs of the same run group. Deliberately nothing about the
// claim payload, the revealed credentials or the revealed inventory: the
// DTO simply has no field for any of it.
type jobDetailDTO struct {
	ID         string                 `json:"id"`
	ZoneID     string                 `json:"zone_id"`
	Kind       string                 `json:"kind" enum:"run,adhoc,connection_test,bootstrap,rotate_key,revoke_key,sync_repo"`
	Status     string                 `json:"status" enum:"queued,claimed,running,cancelling,succeeded,failed,cancelled,error"`
	Template   *jobTemplateSummaryDTO `json:"template"`
	RunGroupID string                 `json:"run_group_id"`
	Trigger    string                 `json:"trigger" enum:"manual,schedule,webhook,system,chain"`
	TriggerRef string                 `json:"trigger_ref,omitempty" doc:"The schedule or webhook trigger that started the job"`
	CheckMode  bool                   `json:"check_mode" doc:"A dry run: the play ran in check mode"`
	DryRun     *dryRunDTO             `json:"dry_run,omitempty" doc:"A dry run's options; absent for every other job"`
	ActorName  string                 `json:"actor_name,omitempty"`
	WorkerName string                 `json:"worker_name,omitempty"`
	Hosts      []string               `json:"hosts" doc:"The job's target host ids"`
	Stats      map[string]any         `json:"stats"`
	Error      string                 `json:"error,omitempty"`

	WithdrawnAtClaim bool       `json:"withdrawn_at_claim" doc:"The job was refused at its first claim because its run's approval was withdrawn; it ran nothing. Its status is still error"`
	Attempts         int        `json:"attempts" doc:"How often the job was claimed; a requeued job's events carry their attempt"`
	StartedAt        *time.Time `json:"started_at,omitempty"`
	FinishedAt       *time.Time `json:"finished_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	// Group lists the sibling jobs of the same run group (id/zone/status),
	// so the UI can show a grouped run.
	Group []jobGroupMemberDTO `json:"group"`
	// VaultIdentities is the run's resolved vault identity set (spec
	// decision 3): the price of decision 1, where a repository and its
	// template may each configure vault passwords — two places to search
	// when a play cannot decrypt, since Ansible's own failure never says
	// which label was missing. Empty for a run whose playbook has no
	// repository, or none configured on either side.
	VaultIdentities []jobVaultIdentityDTO `json:"vault_identities"`
	// VaultIdentitiesSource says where VaultIdentities came from (backlog
	// 2.91): "recorded" when it is what the claim actually resolved and
	// wrote at the time (internal/jobs/queue_sql.go's claim, migration
	// 00064), "computed" when it is a live resolution against the
	// repository's and template's CURRENT configuration — the only honest
	// answer for a run still queued (a forecast, not history yet), one
	// claimed before the migration existed, or a job cancelled before it
	// was ever claimed. Showing the set without saying which one it is
	// would trade the bug this field exists to close for a quieter version
	// of the same thing: an old run displaying today's values while still
	// looking like its own record.
	VaultIdentitiesSource string `json:"vault_identities_source" enum:"recorded,computed"`
	// CancelStopsPlay is the claiming worker's word that cancelling the
	// job stops the play on the worker (backlog 2.113). The run view keeps
	// its stronger warning on a cancelled run without it: an older worker,
	// or one without the play supervisor, only stops following the play.
	// Chain is the job chaining block: the run this one follows up and the
	// follow-ups it is planned with.
	Chain           chainDTO `json:"chain"`
	CancelStopsPlay bool     `json:"cancel_stops_play" doc:"Whether the worker that claimed the job stops the play when the job is cancelled. False when it does not, and when no worker said so: never claimed, requeued, or claimed by an older worker"`
	PinnedCommit    string   `json:"pinned_commit,omitempty" doc:"The commit the run checks out instead of its repository's branch tip: the commit the person who approved its run request saw. Absent for a run of the branch tip"`
	// EnrollTokens counts the agent enrollment tokens the run handed its
	// hosts (spec 2026-11-25 B). Counts only: a token itself is never
	// served.
	EnrollTokens *jobEnrollTokensDTO `json:"enroll_tokens,omitempty" doc:"The agent enrollment tokens the run handed its hosts, as counts. Absent for a run that minted none"`
}

// jobEnrollTokensDTO is how many enrollment tokens a run's claims minted
// and how many an agent enrolled with.
type jobEnrollTokensDTO struct {
	Minted int `json:"minted" doc:"Tokens minted for the run's hosts without an agent, over all its claims (a re-claim mints afresh)"`
	Used   int `json:"used" doc:"Tokens an agent enrolled with; the unused ones are revoked when the run ends"`
}

// jobVaultIdentityDTO is one vault id the run detail shows, and whether it
// came from the template or the repository — spec decision 3's own reason
// for existing: a label collision resolved silently (decision 2) becomes
// visible here.
type jobVaultIdentityDTO struct {
	Label        string `json:"label"`
	CredentialID string `json:"credential_id"`
	FromTemplate bool   `json:"from_template"`
}

func toJobDetailDTO(j jobs.Job, group []jobs.Job) jobDetailDTO {
	out := jobDetailDTO{
		ID: j.ID.String(), ZoneID: j.ZoneID.String(), Kind: string(j.Kind),
		Status: string(j.Status), RunGroupID: j.RunGroupID.String(), Trigger: j.Trigger,
		ActorName: j.ActorName, WorkerName: j.WorkerName,
		Stats: j.Stats, Error: j.Error, Attempts: j.Attempts, StartedAt: j.StartedAt, FinishedAt: j.FinishedAt,
		CancelStopsPlay: j.CancelStopsPlay, CheckMode: j.CheckMode, DryRun: toDryRunDTO(j.DryRun),
		WithdrawnAtClaim: j.WithdrawnAtClaim(), PinnedCommit: j.PinnedCommit,
	}
	if j.TriggerRef != nil {
		out.TriggerRef = j.TriggerRef.String()
	}
	// Only a run that minted tokens: a confirmed list with nothing to mint
	// (a dry run, every host already had an agent) shows no counts.
	if j.EnrollTokensMinted > 0 {
		out.EnrollTokens = &jobEnrollTokensDTO{Minted: j.EnrollTokensMinted, Used: j.EnrollTokensUsed}
	}
	out.Hosts = make([]string, len(j.HostIDs))
	for i, h := range j.HostIDs {
		out.Hosts[i] = h.String()
	}
	if j.Stats == nil {
		out.Stats = map[string]any{}
	}
	if j.TemplateID != nil {
		name := j.TemplateName
		if name == "" {
			// A dangling template_id: the template was deleted after the
			// run was created. The run view shows what it was, not a 404.
			name = "(deleted)"
		}
		out.Template = &jobTemplateSummaryDTO{ID: j.TemplateID.String(), Name: name}
	}
	out.Group = make([]jobGroupMemberDTO, 0, len(group))
	for _, g := range group {
		if g.ID == j.ID {
			continue // the detail's own job is not its own sibling
		}
		out.Group = append(out.Group, jobGroupMemberDTO{ID: g.ID.String(), ZoneID: g.ZoneID.String(), Status: string(g.Status), WithdrawnAtClaim: g.WithdrawnAtClaim()})
	}
	return out
}

// vaultIdentitiesRecorded and vaultIdentitiesComputed are
// jobDetailDTO.VaultIdentitiesSource's two values (backlog 2.91): which one
// a response carries is the difference between reporting what a run was
// actually given and reporting what its repository and template currently
// say, mislabelled as the same thing.
const (
	vaultIdentitiesRecorded = "recorded"
	vaultIdentitiesComputed = "computed"
)

// runVaultIdentities answers what the run detail's Vault identities card
// shows, and which of the two sources (backlog 2.91) it came from.
//
// A claimed run's own record always wins and is never recomputed:
// internal/jobs/queue_sql.go's claim resolves and writes it in the same
// transaction that marks the job running, so j.VaultIdentitiesRecorded true
// means this is exactly what the run was given — unaffected by any edit to
// the repository or template made since, which is the entire reason this
// column exists (migration 00064). Decoding the stored record needs no
// service call at all, unlike the live path below.
//
// Nothing was ever recorded for exactly three cases, and only for them: a
// run still queued (today's configuration IS the right answer — a forecast,
// not history yet), one claimed before migration 00064 shipped, and a job
// cancelled before it was ever claimed. All three fall back to the same
// live resolution the old code always ran: the repository's own labelled
// set unioned with its template's, the template's winning a label
// collision (decision 2). It is composed from three services rather than
// one because the answer spans the repository, the playbook and the
// template — none of which jobs.Job holds a cross-reference deep enough to
// answer alone, and jobs.Service itself cannot reach repos.Service (the
// reverse import exists for EnqueueSync, see jobs.VaultIdentity's own
// comment). A deleted template, playbook or repository degrades to no
// identities rather than failing the whole detail view — the same posture
// the dangling template_id above already takes ("(deleted)", not a 404).
func runVaultIdentities(ctx context.Context, deps Deps, orgID uuid.UUID, j jobs.Job) ([]jobVaultIdentityDTO, string, error) {
	if j.VaultIdentitiesRecorded {
		out := make([]jobVaultIdentityDTO, len(j.ResolvedVaultIdentities))
		for i, id := range j.ResolvedVaultIdentities {
			out[i] = jobVaultIdentityDTO{Label: id.Label, CredentialID: id.CredentialID.String(), FromTemplate: id.FromTemplate}
		}
		return out, vaultIdentitiesRecorded, nil
	}
	if j.Kind != jobs.KindRun || j.TemplateID == nil {
		return nil, vaultIdentitiesComputed, nil
	}
	tmpl, err := deps.Templates.Get(ctx, orgID, *j.TemplateID)
	if errors.Is(err, templates.ErrNotFound) {
		return nil, vaultIdentitiesComputed, nil
	}
	if err != nil {
		return nil, "", err
	}
	pb, err := deps.Playbooks.Get(ctx, orgID, tmpl.PlaybookID)
	if errors.Is(err, playbooks.ErrNotFound) {
		return nil, vaultIdentitiesComputed, nil
	}
	if err != nil {
		return nil, "", err
	}
	if pb.RepoID == nil {
		return nil, vaultIdentitiesComputed, nil // an inline playbook has no repository to decrypt
	}
	repo, err := deps.Repos.Get(ctx, orgID, *pb.RepoID)
	if errors.Is(err, repos.ErrNotFound) {
		return nil, vaultIdentitiesComputed, nil
	}
	if err != nil {
		return nil, "", err
	}
	templateVault := make([]repos.VaultIdentity, len(tmpl.VaultCredentials))
	for i, vc := range tmpl.VaultCredentials {
		templateVault[i] = vc.ToVaultIdentity()
	}
	resolved := repos.ResolveVaultIdentities(repo.VaultIdentities, templateVault)
	out := make([]jobVaultIdentityDTO, len(resolved))
	for i, id := range resolved {
		out[i] = jobVaultIdentityDTO{Label: id.Label, CredentialID: id.CredentialID.String(), FromTemplate: id.FromTemplate}
	}
	return out, vaultIdentitiesComputed, nil
}

type jobListInput struct {
	Org        string `path:"org"`
	Status     string `query:"status" doc:"A run status, or active for the live runs (queued, claimed, running, cancelling)"`
	Kind       string `query:"kind"`
	TemplateID string `query:"template_id"`
	PlaybookID string `query:"playbook_id" doc:"Only runs of templates that currently use this playbook (a template switched to another playbook takes its run history with it); runs without a template never match"`
	Group      string `query:"group"`
	Trigger    string `query:"trigger" doc:"manual, schedule, webhook, system or chain"`
	TriggerRef string `query:"trigger_ref" doc:"Only the runs this schedule or webhook trigger started"`
	HostID     string `query:"host_id" doc:"Only the runs that targeted this host (the host was one of the run's target hosts)"`
	CheckMode  string `query:"check_mode" enum:"true,false" doc:"true for the dry runs only, false for the real runs only; both when omitted"`
	Cursor     string `query:"cursor"`
	Limit      int    `query:"limit"`
	// Page switches the list to offset paging (see PageQuery); Sort is the
	// whitelist of jobs.Sort* keys, newest first by default.
	PageQuery
	Sort string `query:"sort" enum:"created,status,kind,trigger"`
}

type jobListOutput struct {
	Body struct {
		Jobs       []jobDTO `json:"jobs"`
		NextCursor string   `json:"next_cursor" doc:"Empty in page mode"`
		Total      *int     `json:"total,omitempty" doc:"Runs matching the filters; page mode only"`
	}
}

type jobGetInput struct {
	Org string `path:"org"`
	ID  string `path:"id"`
}

// jobWaitInput is GET …/jobs/{id}, which can wait for a status change.
type jobWaitInput struct {
	Org    string `path:"org"`
	ID     string `path:"id"`
	Wait   int    `query:"wait" minimum:"0" maximum:"25" default:"0" doc:"Seconds to wait (0 to 25, default 0) for the status to change before answering; the answer is the current picture either way"`
	Unless string `query:"unless" maxLength:"40" doc:"The status the caller already knows: the wait ends once the status differs from it. Without it, the status at the first read is the one waited out"`
}

// templateRunInput is POST .../job-templates/{id}/run: no body runs the
// template on its whole scope; host_id narrows the run to that one host
// (backlog 7.76). The body is optional and nullable: before host_id existed
// the route took no body at all and ignored whatever was sent, so a client
// posting a JSON null keeps working. An empty host_id is refused (422)
// rather than read as "no narrowing", which would run every target.
type templateRunInput struct {
	Org  string `path:"org"`
	ID   string `path:"id"`
	Body *struct {
		_      struct{} `nullable:"true"`
		HostID string   `json:"host_id,omitempty" minLength:"1" doc:"Run on this one host only; it must be among the template's targets"`
		// FollowUps replaces the template's follow-ups for this run: omitted
		// keeps them, an empty list runs none.
		FollowUps *[]string `json:"follow_ups,omitempty" maxItems:"10" doc:"Template ids to start after this run succeeds, instead of the template's own follow-ups; an empty list starts none"`
		// EnrollHostIDs is the hosts the person confirmed the run enrols
		// the agent on (spec 2026-11-25 B).
		EnrollHostIDs *[]string `json:"enroll_host_ids,omitempty" doc:"For a template that enrols agents: the hosts you confirmed the run enrols the agent on, as the enrollment preview listed them; required for such a template, refused for any other and for a dry run"`
		// CheckMode and Diff start the run as a dry run (backlog 2.150).
		CheckMode bool  `json:"check_mode,omitempty" doc:"Start it as a dry run: Ansible's check mode, which changes nothing except tasks marked to run anyway; the run starts no follow-ups (follow_ups is refused) and enrols no agents"`
		Diff      *bool `json:"diff,omitempty" doc:"With check_mode: show the differences a task would make; true when omitted. Refused without check_mode"`
	}
}

// jobRetryInput is the retry route's input: the hosts its person
// confirmed it enrols the agent on, for a template with agent enrollment.
type jobRetryInput struct {
	Org  string `path:"org"`
	ID   string `path:"id"`
	Body *struct {
		_             struct{}  `nullable:"true"`
		EnrollHostIDs *[]string `json:"enroll_host_ids,omitempty" doc:"For a template that enrols agents: the failed hosts you confirmed the retry enrols the agent on, as the enrollment preview listed them; required for such a template, refused for any other and for a dry run"`
		CheckMode     bool      `json:"check_mode,omitempty" doc:"Retry the failed hosts as a dry run: Ansible's check mode, which changes nothing except tasks marked to run anyway; it copies no follow-ups and enrols no agents"`
		Diff          *bool     `json:"diff,omitempty" doc:"With check_mode: show the differences a task would make; true when omitted. Refused without check_mode"`
	}
}

type jobDetailOutput struct {
	Body struct {
		Job jobDetailDTO `json:"job"`
	}
}

// jobStartOutput is the 202 body of POST .../run and POST
// .../retry-failed: the jobs the action created (one per involved zone,
// all sharing a run group), so the SPA can navigate to the run view.
type jobStartOutput struct {
	Body struct {
		Jobs []jobDTO `json:"jobs"`
	}
}

type jobCancelOutput struct {
	Body struct {
		Job struct {
			ID     string `json:"id"`
			Status string `json:"status" enum:"queued,claimed,running,cancelling,succeeded,failed,cancelled,error"`
		} `json:"job"`
	}
}

type jobEventsInput struct {
	Org   string   `path:"org"`
	ID    string   `path:"id"`
	After int64    `query:"after" doc:"Only events with a greater sequence number come back"`
	Limit int      `query:"limit" minimum:"1" maximum:"1000" default:"1000" doc:"At most this many events (in sequence order); continue with after=next_after. An empty list means nothing new yet: ask again with the same after"`
	Host  string   `query:"host" maxLength:"255" doc:"Only this host's events (exact name)"`
	Task  string   `query:"task" maxLength:"255" doc:"Only events whose task name contains this, in any case"`
	Role  string   `query:"role" maxLength:"255" doc:"Only events of this role's tasks (task names reading \"<role> : <task>\"), in any case"`
	State []string `query:"state,explode" doc:"Only events in these states: ok, changed, skipped, failed, unreachable, task, stdout, recap (also run_start, run_end, error, fatal). Repeat the parameter or join states with commas"`
}

// eventStates splits the state parameter: each value may itself be a comma
// list. An empty entry is kept so the service refuses it.
func eventStates(values []string) []string {
	var out []string
	for _, v := range values {
		out = append(out, strings.Split(v, ",")...)
	}
	return out
}

type jobEventDTO struct {
	Seq     uint64         `json:"seq" doc:"The event's position in the job's log, strictly increasing across attempts"`
	Attempt int            `json:"attempt" doc:"The claim attempt that produced the event (0 for events recorded before attempts were counted)"`
	At      time.Time      `json:"at"`
	Host    string         `json:"host"`
	Task    string         `json:"task"`
	State   string         `json:"state"`
	Payload map[string]any `json:"payload" doc:"The event payload as stored (a bare stdout line reads as {\"text\": \"...\"})"`
}

func toJobEventDTO(e jobs.Event) jobEventDTO {
	return jobEventDTO{
		Seq: e.Seq, Attempt: e.Attempt, At: e.At, Host: e.Host, Task: e.Task, State: e.State,
		Payload: normalizeEventPayload(e.Payload),
	}
}

// normalizeEventPayload decodes the stored jsonb into a map for the wire
// shape, whatever the at-rest normalization made of it (a JSON object
// passes through, a bare string lands under "text", nothing stays empty).
func normalizeEventPayload(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return map[string]any{}
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err == nil {
		return doc
	}
	var scalar any
	if err := json.Unmarshal(raw, &scalar); err == nil {
		return map[string]any{"text": scalar}
	}
	return map[string]any{}
}

type jobEventsOutput struct {
	Body struct {
		Events    []jobEventDTO `json:"events"`
		NextAfter int64         `json:"next_after" doc:"The sequence number of the last event returned (the request's after when none was): pass it as after to read on; with no events it stays the same"`
	}
}

type jobStreamInput struct {
	Org string `path:"org"`
	ID  string `path:"id"`
}

// registerJobRoutes wires the run view's routes under /orgs/{org}/jobs:
// the list (keyset-paginated like hosts), one run's detail (with the
// sibling jobs of its run group), its streamed events, the SSE live
// stream, and the run/cancel/retry actions on job templates and jobs.
func registerJobRoutes(hapi huma.API, deps Deps) {
	huma.Post(hapi, "/api/v1/orgs/{org}/job-templates/{id}/run", func(ctx context.Context, in *templateRunInput) (*jobStartOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermJobsRun)
		if err != nil {
			return nil, err
		}
		id, err := parseUUID(in.ID, "template id")
		if err != nil {
			return nil, err
		}
		var onlyHost *uuid.UUID
		if in.Body != nil && in.Body.HostID != "" {
			hostID, err := parseUUID(in.Body.HostID, "host_id")
			if err != nil {
				return nil, err
			}
			onlyHost = &hostID
		}
		var confirmed *[]uuid.UUID
		var check *jobs.RunOverrides
		if in.Body != nil {
			if confirmed, err = parseEnrollHostIDs(in.Body.EnrollHostIDs); err != nil {
				return nil, err
			}
			if check, err = dryRunOverrides(in.Body.CheckMode, in.Body.Diff); err != nil {
				return nil, err
			}
		}
		enroll, err := confirmRunEnrollment(ctx, deps, scope, id, onlyHost, confirmed, check)
		if err != nil {
			return nil, err
		}
		var override *[]uuid.UUID
		if in.Body != nil && in.Body.FollowUps != nil {
			ids := make([]uuid.UUID, len(*in.Body.FollowUps))
			for i, raw := range *in.Body.FollowUps {
				if ids[i], err = parseUUID(raw, "follow_ups"); err != nil {
					return nil, err
				}
			}
			override = &ids
		}
		actor := scope.UserID
		created, err := deps.Jobs.EnqueueRunWith(ctx, scope.OrgID, id, jobs.RunRequest{
			Trigger: jobs.TriggerManual, Actor: &actor, OnlyHost: onlyHost, FollowUps: override, EnrollHostIDs: enroll, Overrides: check,
		})
		if err != nil {
			var fe *jobs.FollowUpsError
			if errors.As(err, &fe) {
				return nil, huma.Error422UnprocessableEntity(err.Error(), &huma.ErrorDetail{Location: "body.follow_ups", Message: err.Error()})
			}
			return nil, mapJobsErr(ctx, err)
		}
		summary := fmt.Sprintf("started %s of job template %s (%d job(s))", startKind(check), id, len(created))
		if onlyHost != nil {
			summary = fmt.Sprintf("started %s of job template %s on host %s (%d job(s))", startKind(check), id, *onlyHost, len(created))
		}
		auditDryRunStart(ctx, check)
		if override != nil {
			summary += " with follow-ups " + followUpNames(ctx, deps, scope.OrgID, *override)
		}
		setAuditObject(ctx, id.String(), summary)
		return jobStart(created), nil
	}, func(o *huma.Operation) { o.DefaultStatus = http.StatusAccepted }, withAudit("runJobTemplate", "job_template"))

	huma.Post(hapi, "/api/v1/orgs/{org}/jobs/{id}/cancel", func(ctx context.Context, in *jobGetInput) (*jobCancelOutput, error) {
		scope, id, err := authorizeCancel(ctx, deps, in.Org, in.ID)
		if err != nil {
			return nil, err
		}
		if err := deps.Jobs.Cancel(ctx, scope.OrgID, id); err != nil {
			return nil, mapJobsErr(ctx, err)
		}
		// Read back the status the cancel produced, so the response says
		// which of the two shapes happened: cancelled outright (queued)
		// or cancelling (the worker must confirm).
		j, err := deps.Jobs.Get(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapJobsErr(ctx, err)
		}
		setAuditObject(ctx, id.String(), fmt.Sprintf("requested cancel of job (now %s)", j.Status))
		out := &jobCancelOutput{}
		out.Body.Job.ID, out.Body.Job.Status = j.ID.String(), string(j.Status)
		return out, nil
	}, withAudit("cancelJob", "job"))

	huma.Post(hapi, "/api/v1/orgs/{org}/jobs/{id}/retry-failed", func(ctx context.Context, in *jobRetryInput) (*jobStartOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermJobsRun)
		if err != nil {
			return nil, err
		}
		id, err := parseUUID(in.ID, "job id")
		if err != nil {
			return nil, err
		}
		var confirmed *[]uuid.UUID
		var check *jobs.RunOverrides
		if in.Body != nil {
			if confirmed, err = parseEnrollHostIDs(in.Body.EnrollHostIDs); err != nil {
				return nil, err
			}
			if check, err = dryRunOverrides(in.Body.CheckMode, in.Body.Diff); err != nil {
				return nil, err
			}
		}
		enroll, err := confirmRetryEnrollment(ctx, deps, scope, id, confirmed, check)
		if err != nil {
			return nil, err
		}
		actor := scope.UserID
		// A retry of a run an approved run request started repeats the
		// request's extra vars (spec 2026-11-25 A), checked again.
		repeated, err := deps.RunRequests.RetryOverrides(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapRunRequestErr(ctx, err)
		}
		created, err := deps.Jobs.RetryFailedWith(ctx, scope.OrgID, id, &actor, withCheck(repeated, check), enroll)
		if err != nil {
			return nil, mapJobsErr(ctx, err)
		}
		verb := "retried"
		if check != nil {
			verb = "started a dry run retrying"
		}
		setAuditObject(ctx, id.String(), fmt.Sprintf("%s %d failed host(s) of job %s", verb, len(created), id))
		auditDryRunStart(ctx, check)
		return jobStart(created), nil
	}, func(o *huma.Operation) { o.DefaultStatus = http.StatusAccepted }, withAudit("retryFailedJobs", "job"))

	huma.Get(hapi, "/api/v1/orgs/{org}/jobs", func(ctx context.Context, in *jobListInput) (*jobListOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermJobsRead)
		if err != nil {
			return nil, err
		}
		filter, err := parseJobListFilter(in.Status, in.Kind, in.TemplateID, in.Group)
		if err != nil {
			return nil, err
		}
		filter.Trigger, filter.TriggerRef, err = parseTriggerFilter(in.Trigger, in.TriggerRef)
		if err != nil {
			return nil, err
		}
		if filter.PlaybookID, err = parseOptionalUUID(&in.PlaybookID, "playbook_id"); err != nil {
			return nil, err
		}
		if in.CheckMode != "" {
			check := in.CheckMode == "true"
			filter.CheckMode = &check
		}
		if in.HostID != "" {
			hostID, err := parseUUID(in.HostID, "host_id")
			if err != nil {
				return nil, err
			}
			filter.HostID = &hostID
		}
		page, err := pageOf(in.PageQuery, in.Sort, in.Cursor, jobs.SortCreated, true)
		if err != nil {
			return nil, err
		}
		var list []jobs.Job
		out := &jobListOutput{}
		if page != nil {
			var total int
			if list, total, err = deps.Jobs.ListPage(ctx, scope.OrgID, filter, *page); err != nil {
				return nil, mapJobsErr(ctx, err)
			}
			out.Body.Total = &total
		} else if list, out.Body.NextCursor, err = deps.Jobs.List(ctx, scope.OrgID, filter, in.Cursor, in.Limit); err != nil {
			return nil, mapJobsErr(ctx, err)
		}
		out.Body.Jobs = make([]jobDTO, len(list))
		for i, j := range list {
			out.Body.Jobs[i] = toJobDTO(j)
		}
		return out, nil
	})

	huma.Get(hapi, "/api/v1/orgs/{org}/jobs/{id}", func(ctx context.Context, in *jobWaitInput) (*jobDetailOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermJobsRead)
		if err != nil {
			return nil, err
		}
		id, err := parseUUID(in.ID, "job id")
		if err != nil {
			return nil, err
		}
		// Authorization was checked above, once; the wait only re-reads the
		// job row, and the heavier picture is built from the final read.
		j, err := waitForChange(ctx, deps, in.Wait, in.Unless, func() (jobs.Job, string, error) {
			j, err := deps.Jobs.Get(ctx, scope.OrgID, id)
			return j, string(j.Status), err
		})
		if err != nil {
			return nil, mapJobsErr(ctx, err)
		}
		// The run group's other jobs, so the UI can show a grouped run.
		// The per-zone jobs of one trigger are few; the list endpoint's
		// own clamp bounds the page.
		group, _, err := deps.Jobs.List(ctx, scope.OrgID, jobs.Filter{RunGroupID: &j.RunGroupID}, "", jobs.MaxListLimit)
		if err != nil {
			return nil, mapJobsErr(ctx, err)
		}
		vaultIdentities, vaultSource, err := runVaultIdentities(ctx, deps, scope.OrgID, j)
		if err != nil {
			slog.ErrorContext(ctx, "resolve run vault identities", "job_id", j.ID, "err", err)
			return nil, huma.Error500InternalServerError("internal error")
		}
		out := &jobDetailOutput{}
		out.Body.Job = toJobDetailDTO(j, group)
		out.Body.Job.VaultIdentities = vaultIdentities
		out.Body.Job.VaultIdentitiesSource = vaultSource
		if out.Body.Job.Chain, err = runChain(ctx, deps, scope.OrgID, j); err != nil {
			slog.ErrorContext(ctx, "read run chain", "job_id", j.ID, "err", err)
			return nil, huma.Error500InternalServerError("internal error")
		}
		return out, nil
	})

	huma.Get(hapi, "/api/v1/orgs/{org}/jobs/{id}/events", func(ctx context.Context, in *jobEventsInput) (*jobEventsOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermJobsRead)
		if err != nil {
			return nil, err
		}
		id, err := parseUUID(in.ID, "job id")
		if err != nil {
			return nil, err
		}
		list, err := deps.Jobs.Events(ctx, scope.OrgID, id, jobs.EventFilter{
			After: in.After, Limit: in.Limit, Host: in.Host, Task: in.Task, Role: in.Role,
			States: eventStates(in.State),
		})
		if err != nil {
			return nil, mapJobsErr(ctx, err)
		}
		out := &jobEventsOutput{}
		out.Body.Events = make([]jobEventDTO, len(list))
		out.Body.NextAfter = in.After
		for i, e := range list {
			out.Body.Events[i] = toJobEventDTO(e)
			out.Body.NextAfter = int64(e.Seq) //nolint:gosec // a job's seq counts its events
		}
		return out, nil
	})

	registerJobStreamRoute(hapi, deps)
	registerChainRoutes(hapi, deps)
}

// jobStart shapes an enqueue response from the jobs the action created.
func jobStart(created []jobs.Job) *jobStartOutput {
	out := &jobStartOutput{}
	out.Body.Jobs = make([]jobDTO, len(created))
	for i, j := range created {
		out.Body.Jobs[i] = toJobDTO(j)
	}
	return out
}

// statusActive is the status filter's pseudo value for the live runs (queued,
// claimed, running, cancelling).
const statusActive = "active"

// parseJobListFilter turns the list route's string-typed query parameters
// into a jobs.Filter, rejecting an unknown status or kind and a malformed
// template/group/zone id with 400 rather than letting it silently match
// nothing (Task 5's review note: the filter strings are validated
// server-side). Empty strings mean "this filter is not set", the same
// contract parseHostListFilter gives its own optional filters.
func parseJobListFilter(statusStr, kindStr, templateStr, groupStr string) (jobs.Filter, error) {
	var f jobs.Filter
	if statusStr != "" {
		if statusStr == statusActive {
			f.Active = true
		} else if s := jobs.Status(statusStr); s.Valid() {
			f.Status = &s
		} else {
			return jobs.Filter{}, huma.Error400BadRequest("invalid status: must be one of active, queued, claimed, running, cancelling, succeeded, failed, cancelled, error")
		}
	}
	if kindStr != "" {
		k := jobs.Kind(kindStr)
		if !k.Valid() {
			return jobs.Filter{}, huma.Error400BadRequest("invalid kind: must be one of run, adhoc, connection_test, bootstrap, rotate_key, revoke_key, sync_repo")
		}
		f.Kind = &k
	}
	if templateStr != "" {
		id, err := uuid.Parse(templateStr)
		if err != nil {
			return jobs.Filter{}, huma.Error400BadRequest("invalid template_id")
		}
		f.TemplateID = &id
	}
	if groupStr != "" {
		id, err := uuid.Parse(groupStr)
		if err != nil {
			return jobs.Filter{}, huma.Error400BadRequest("invalid group")
		}
		f.RunGroupID = &id
	}
	return f, nil
}

// parseTriggerFilter validates the runs list's trigger filters (spec
// 2026-09-18 §8): a known trigger kind and a well-formed trigger id.
func parseTriggerFilter(kind, ref string) (*string, *uuid.UUID, error) {
	var k *string
	switch kind {
	case "":
	case jobs.TriggerManual, jobs.TriggerSchedule, jobs.TriggerWebhook, jobs.TriggerSystem, jobs.TriggerChain:
		k = &kind
	default:
		return nil, nil, huma.Error400BadRequest("invalid trigger: must be one of manual, schedule, webhook, system, chain")
	}
	if ref == "" {
		return k, nil, nil
	}
	id, err := uuid.Parse(ref)
	if err != nil {
		return nil, nil, huma.Error400BadRequest("invalid trigger_ref")
	}
	return k, &id, nil
}

// authorizeCancel is the cancel route's gate: jobs.run, or — for a token
// whose run request started the job (spec 2026-11-16 assistant access) —
// jobs.request, so an assistant can stop what it asked for and nothing
// else.
func authorizeCancel(ctx context.Context, deps Deps, org, rawID string) (Scope, uuid.UUID, error) {
	scope, err := requireOrg(ctx, deps, org, tenancy.PermJobsRun)
	if err == nil {
		id, perr := parseUUID(rawID, "job id")
		return scope, id, perr
	}
	reqScope, reqErr := requireOrg(ctx, deps, org, tenancy.PermJobsRequest)
	if reqErr != nil || reqScope.TokenID == nil {
		return Scope{}, uuid.Nil, err
	}
	id, perr := parseUUID(rawID, "job id")
	if perr != nil {
		return Scope{}, uuid.Nil, perr
	}
	j, getErr := deps.Jobs.Get(ctx, reqScope.OrgID, id)
	if getErr != nil {
		return Scope{}, uuid.Nil, mapJobsErr(ctx, getErr)
	}
	own, ownErr := deps.RunRequests.CreatedByToken(ctx, reqScope.OrgID, j.RunGroupID, *reqScope.TokenID)
	if ownErr != nil {
		slog.ErrorContext(ctx, "cancel: look up the run request", "err", ownErr)
		return Scope{}, uuid.Nil, huma.Error500InternalServerError("internal error")
	}
	if !own {
		return Scope{}, uuid.Nil, err
	}
	return reqScope, id, nil
}

// mapJobsErr converts the jobs package's sentinels to HTTP errors, the
// same shape every other resource's mapper gives its own package's
// sentinels: anything not recognized is logged server-side and replaced
// with a generic 500 rather than ever reaching the client. ErrInvalidCursor
// is the one error a caller can cause via a tampered ?cursor= value — the
// same 400 mapHostsErr gives hosts.ErrInvalidCursor. ErrNothingToRetry and
// ErrNotRunning are action-specific conflicts: a finished run with no
// failed host to re-run, and a job whose state the cancel no longer
// applies to.
func mapJobsErr(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, jobs.ErrInvalidDryRun):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, jobs.ErrDryRunNotRetryable):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, jobs.ErrInvalidInput):
		return huma.Error400BadRequest(err.Error())
	case errors.Is(err, jobs.ErrInvalidCursor):
		return huma.Error400BadRequest("invalid cursor")
	case errors.Is(err, jobs.ErrNotFound):
		return huma.Error404NotFound("not found")
	case errors.Is(err, jobs.ErrNotRunning):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, jobs.ErrNothingToRetry):
		return huma.Error422UnprocessableEntity("nothing to retry")
	case errors.Is(err, jobs.ErrEmptyScope):
		return huma.Error422UnprocessableEntity("the template's scope matches no managed host")
	case errors.Is(err, jobs.ErrHostNotInScope):
		return huma.Error422UnprocessableEntity(jobs.ErrHostNotInScope.Error())
	case errors.Is(err, jobs.ErrTemplateNotReady):
		// A projection of an installation-owned definition (spec v0.2f)
		// whose playbook has not been registered in this organization yet
		// — jobs.ErrTemplateNotReady's own doc comment on why this must
		// not collapse into the 404 below: the template is visibly in the
		// caller's own list, so "not found" would be undiagnosable.
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, jobs.ErrHostKeyChanged):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, jobs.ErrUnpinnedHosts):
		// The organization requires pinned hosts (backlog 2.44): the run
		// is refused, naming the hosts without a full pin. 422, the same
		// class huma's body validation reports.
		return huma.Error422UnprocessableEntity(err.Error())
	default:
		slog.ErrorContext(ctx, "unmapped jobs error", "err", err)
		return huma.Error500InternalServerError("internal error")
	}
}
