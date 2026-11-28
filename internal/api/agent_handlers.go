package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/agents"
	"github.com/noixdev/pulsix/internal/enrolltoken"
	"github.com/noixdev/pulsix/internal/hosts"
	"github.com/noixdev/pulsix/internal/tenancy"
	"github.com/noixdev/pulsix/internal/versioncompat"
)

// The Agents page and the host's Agent card (v0.3a, spec §8). Reading is
// a viewer's right — which hosts report is part of seeing the fleet —
// and enrolling or ending an agent is an operator's, the same bar
// hosts.write clears. The enrollment token itself is returned exactly
// once, by the route that creates it.

// defaultTokenMinutes and maxTokenMinutes bound how long an agent
// enrollment token may live. The default is the registry's own
// agents.AgentTTL (an hour, like the worker side's fixed one), so the two
// cannot drift apart; the ceiling (a week) is what a staged rollout needs
// — a token left valid for longer is a credential nobody is watching.
const (
	defaultTokenMinutes = int(agents.AgentTTL / time.Minute)
	maxTokenMinutes     = 7 * 24 * 60
)

type agentDTO struct {
	HostID        string     `json:"host_id"`
	HostName      string     `json:"host_name"`
	AgentName     string     `json:"agent_name"`
	Version       string     `json:"version,omitempty"`
	VersionStatus string     `json:"version_status" enum:"current,previous_minor,update_required,newer,unknown" doc:"The build version against the manager's: the same or the previous minor version is accepted; update_required is older than that, newer is above the manager's"`
	Status        string     `json:"status" enum:"online,offline" doc:"online = a heartbeat within three of the agent's own heartbeat intervals, and never less than 90 seconds"`
	LastSeen      *time.Time `json:"last_seen,omitempty"`
	CertExpiresAt *time.Time `json:"cert_expires_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	// SecretNames and SecretsState are the agent's last report on its
	// local configuration file (backlog 3.5): never a value, only names.
	// Both are null when the agent has not reported — an agent older than
	// agent.yaml, or one that has not sent a heartbeat since it enrolled —
	// which is not the same as an empty list ("no secrets").
	SecretNames  []string `json:"secret_names" nullable:"true" doc:"The names of the secrets the agent loaded from its agent.yaml, sorted; null when unknown (an agent too old to report them, or no heartbeat yet)"`
	SecretsState *string  `json:"secrets_state" nullable:"true" doc:"The state of the agent's agent.yaml: absent, ok, or the error that made the agent drop every secret; null when unknown"`
	// LocalCheckProblems is the agent's last report on the checks defined
	// in its agent.yaml (backlog 3.5a): why entries do not run. Null when
	// the agent has not reported, like the secret names; an agent from 3.5
	// (agent.yaml, but no checks section yet) reports an empty list.
	LocalCheckProblems []string `json:"local_check_problems" nullable:"true" doc:"The problems with the checks defined in the agent's agent.yaml, one line each: the agent's own reported problems first, then one line per local check the server ignores (key and reason, never its params); empty when there is none or the agent predates checks in agent.yaml, null when unknown (an agent older than agent.yaml, or no heartbeat yet)"`
	// ConfigVersion, ConfigExpected and ConfigCheckedAt are the manager's
	// latest comparison of the check configuration the agent runs against
	// the one it resolved for the host (backlog 3.13c). All three are
	// omitted until a comparison ran; the empty string is a real report
	// (an agent that has applied no configuration yet).
	ConfigVersion   *string    `json:"config_version,omitempty" doc:"The check configuration version the agent reported at the last comparison; empty when it had applied none yet. Omitted until the manager has compared"`
	ConfigExpected  *string    `json:"config_expected,omitempty" doc:"The check configuration version the manager resolved for the host at the last comparison. Omitted until the manager has compared"`
	ConfigCheckedAt *time.Time `json:"config_checked_at,omitempty" doc:"When the stored comparison was written: at once when either version changes, otherwise again once it is 10 minutes old. Omitted until the manager has compared"`
	// ProbesSupported is the agent's last heartbeat flag (backlog 3.13a,
	// 3.82): whether it is a candidate vantage point at all.
	ProbesSupported bool `json:"probes_supported" doc:"Whether the agent probes other hosts' synthetic checks as a vantage point: false for an agent too old to, for one whose local configuration turns it off, and while that configuration is refused"`
	// StatusPage is the agent's last heartbeat report on its local status
	// page (backlog 3.132); null when it never reported one.
	StatusPage *string `json:"status_page" nullable:"true" enum:"off,loopback,network,failed" doc:"Whether the agent's local status page is on: off; loopback (on, reachable from the host itself only); network (on, reachable over the network with a token, over HTTPS); failed (its local configuration asks for it, but the settings are refused or the page could not start — the agent's log says why). Null when unknown (an agent too old to report it, or no heartbeat yet). The address, port and token are never reported"`
	// ResultDrops and LastCheckLoss are what the agent last reported it
	// dropped from its disconnect buffers (backlog 3.27); omitted when it
	// never reported, which is not zero (huma has no nullable object).
	ResultDrops   *agentResultDropsDTO `json:"result_drops,omitempty" doc:"The results the agent dropped without sending them since it started: its buffer overflowed while it could not reach the server, or a reconnect failed and the results it held aged out meanwhile. Omitted when unknown (an agent too old to report it, or no heartbeat yet), which is not zero; a since markedly later than before means the agent restarted and counts again from zero"`
	LastCheckLoss *agentCheckLossDTO   `json:"last_check_loss,omitempty" doc:"The agent's latest loss of the host's own check results: how many, and the oldest and newest of their timestamps — the gap they leave in the host's graphs. Kept across agent restarts until a later loss replaces it; omitted when none was reported"`
}

type agentResultDropsDTO struct {
	Since        time.Time `json:"since" doc:"When the agent process started counting: the agent's clock now minus how long it has run, so a clock set after the agent started is followed; it may move by seconds as the clock is adjusted"`
	CheckResults int64     `json:"check_results" minimum:"0" doc:"The host's own check results dropped since then"`
	ProbeResults int64     `json:"probe_results" minimum:"0" doc:"Probe results for other hosts' synthetic checks dropped since then"`
}

type agentCheckLossDTO struct {
	Count  int64     `json:"count" minimum:"1"`
	Oldest time.Time `json:"oldest" doc:"The oldest dropped sample's own timestamp (the agent's clock)"`
	Newest time.Time `json:"newest" doc:"The newest dropped sample's own timestamp (the agent's clock)"`
}

type agentTokenDTO struct {
	ID        string    `json:"id"`
	ZoneID    string    `json:"zone_id"`
	HostID    string    `json:"host_id,omitempty" doc:"Set when the token is bound to an existing host"`
	NameHint  string    `json:"name_hint,omitempty"`
	MaxUses   int       `json:"max_uses"`
	Uses      int       `json:"uses"`
	ExpiresAt time.Time `json:"expires_at"`
	CreatedAt time.Time `json:"created_at"`
	JobID     string    `json:"job_id,omitempty" doc:"Set when a run minted the token for its host (a template with agent enrollment); the run revokes it when it ends"`
}

type agentOrgInput struct {
	Org string `path:"org"`
}

type agentHostInput struct {
	Org    string `path:"org"`
	HostID string `path:"host_id"`
}

type agentHostPathInput struct {
	Org string `path:"org"`
	ID  string `path:"id"`
}

type agentTokenIDInput struct {
	Org string `path:"org"`
	ID  string `path:"id"`
}

type agentListOutput struct {
	Body struct {
		Agents []agentDTO `json:"agents"`
	}
}

type agentOutput struct {
	Body struct {
		Agent agentDTO `json:"agent"`
	}
}

type agentTokenListOutput struct {
	Body struct {
		Tokens []agentTokenDTO `json:"tokens"`
	}
}

type agentTokenCreateInput struct {
	Org  string `path:"org"`
	Body struct {
		ZoneID           string `json:"zone_id" format:"uuid" doc:"The zone a host created by this token lands in"`
		HostID           string `json:"host_id,omitempty" format:"uuid" doc:"Bind the token to an existing host; omit to let the first enrollment create one"`
		NameHint         string `json:"name_hint,omitempty" maxLength:"64" doc:"The name a created host gets; the agent's own name wins when empty"`
		MaxUses          int    `json:"max_uses" minimum:"1" maximum:"100" doc:"How many agents may redeem this token"`
		ExpiresInMinutes int    `json:"expires_in_minutes,omitempty" minimum:"1" maximum:"10080" doc:"Lifetime from now; 60 when omitted"`
	}
}

type agentTokenCreateOutput struct {
	Body struct {
		TokenRecord           agentTokenDTO `json:"token_record"`
		Token                 string        `json:"token" doc:"Shown once — the manager stores only its hash"`
		InstallCommand        string        `json:"install_command" doc:"Run this on the host to install and enrol the agent"`
		InstallCommandWindows string        `json:"install_command_windows" doc:"Run this in PowerShell as administrator on a Windows host"`
	}
}

func toAgentDTO(v agents.View, managerVersion string) agentDTO {
	dto := agentDTO{
		HostID: v.HostID.String(), HostName: v.HostName, AgentName: v.AgentName, Version: v.Version,
		VersionStatus: string(versioncompat.Of(managerVersion, v.Version)),
		LastSeen:      v.LastSeen, CertExpiresAt: v.CertNotAfter, CreatedAt: v.CreatedAt, Status: "offline",
		ProbesSupported: v.ProbesSupported, StatusPage: v.StatusPage,
	}
	if v.Online {
		dto.Status = "online"
	}
	if c := v.Config; c.Known {
		reported, expected, at := c.Reported, c.Expected, c.CheckedAt
		dto.ConfigVersion, dto.ConfigExpected, dto.ConfigCheckedAt = &reported, &expected, &at
	}
	if v.Secrets.Known {
		state := v.Secrets.State
		dto.SecretNames, dto.SecretsState = v.Secrets.Names, &state
		if dto.SecretNames == nil {
			dto.SecretNames = []string{}
		}
	}
	if d := v.Drops; d != nil {
		dto.ResultDrops = &agentResultDropsDTO{Since: d.Since, CheckResults: d.CheckResults, ProbeResults: d.ProbeResults}
	}
	if l := v.LastCheckLoss; l != nil {
		dto.LastCheckLoss = &agentCheckLossDTO{Count: l.Count, Oldest: l.Oldest, Newest: l.Newest}
	}
	if v.LocalChecks.Known {
		dto.LocalCheckProblems = v.LocalChecks.Problems
		if dto.LocalCheckProblems == nil {
			dto.LocalCheckProblems = []string{}
		}
	}
	return dto
}

func toAgentTokenDTO(t agents.Token) agentTokenDTO {
	dto := agentTokenDTO{
		ID: t.ID.String(), ZoneID: t.ZoneID.String(), NameHint: t.NameHint,
		MaxUses: t.MaxUses, Uses: t.Uses, ExpiresAt: t.ExpiresAt, CreatedAt: t.CreatedAt,
	}
	if t.HostID != nil {
		dto.HostID = t.HostID.String()
	}
	if t.JobID != nil {
		dto.JobID = t.JobID.String()
	}
	return dto
}

// registerAgentRoutes wires the agent administration surface.
func registerAgentRoutes(hapi huma.API, deps Deps) {
	huma.Get(hapi, "/api/v1/orgs/{org}/agents", func(ctx context.Context, in *agentOrgInput) (*agentListOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermAgentsRead)
		if err != nil {
			return nil, err
		}
		list, err := deps.Agents.ListView(ctx, scope.OrgID)
		if err != nil {
			return nil, mapAgentsErr(ctx, err)
		}
		out := &agentListOutput{}
		out.Body.Agents = make([]agentDTO, len(list))
		for i, v := range list {
			out.Body.Agents[i] = toAgentDTO(v, deps.Version)
		}
		return out, nil
	})

	huma.Get(hapi, "/api/v1/orgs/{org}/hosts/{id}/agent", func(ctx context.Context, in *agentHostPathInput) (*agentOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermAgentsRead)
		if err != nil {
			return nil, err
		}
		hostID, err := parseUUID(in.ID, "host id")
		if err != nil {
			return nil, err
		}
		v, err := deps.Agents.ViewByHost(ctx, scope.OrgID, hostID)
		if err != nil {
			return nil, mapAgentsErr(ctx, err)
		}
		out := &agentOutput{}
		out.Body.Agent = toAgentDTO(v, deps.Version)
		return out, nil
	})

	huma.Post(hapi, "/api/v1/orgs/{org}/agents/{host_id}/revoke", func(ctx context.Context, in *agentHostInput) (*okOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermAgentsWrite)
		if err != nil {
			return nil, err
		}
		hostID, err := parseUUID(in.HostID, "host id")
		if err != nil {
			return nil, err
		}
		// Read first: the revocation's audit line names the agent, and a
		// host without one must answer 404 rather than report success.
		v, err := deps.Agents.ViewByHost(ctx, scope.OrgID, hostID)
		if err != nil {
			return nil, mapAgentsErr(ctx, err)
		}
		if err := deps.Agents.Revoke(ctx, scope.OrgID, hostID); err != nil {
			return nil, mapAgentsErr(ctx, err)
		}
		// Nothing reports for this host any more. The flip is separate
		// from the revocation on purpose: monitored is a host capability
		// with its own partial-update rules (hosts.Service), not a column
		// the agent registry owns.
		monitored := false
		if _, err := deps.Hosts.SetCapabilities(ctx, scope.OrgID, hostID, nil, &monitored); err != nil && !errors.Is(err, hosts.ErrNotFound) {
			return nil, mapAgentsErr(ctx, err)
		}
		setAuditObject(ctx, hostID.String(), fmt.Sprintf("revoked agent %s on host %s", v.AgentName, v.HostName))
		return &okOutput{}, nil
	}, withAudit("revokeAgent", "agent"))

	huma.Get(hapi, "/api/v1/orgs/{org}/agents/tokens", func(ctx context.Context, in *agentOrgInput) (*agentTokenListOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermAgentsRead)
		if err != nil {
			return nil, err
		}
		list, err := deps.Agents.ListTokens(ctx, scope.OrgID)
		if err != nil {
			return nil, mapAgentsErr(ctx, err)
		}
		out := &agentTokenListOutput{}
		out.Body.Tokens = make([]agentTokenDTO, len(list))
		for i, t := range list {
			out.Body.Tokens[i] = toAgentTokenDTO(t)
		}
		return out, nil
	})

	huma.Post(hapi, "/api/v1/orgs/{org}/agents/tokens", func(ctx context.Context, in *agentTokenCreateInput) (*agentTokenCreateOutput, error) {
		// Credentials do not mint credentials (backlog 7.49): an agent
		// enrollment token mints an identity (a host agent with a client certificate)
		// that outlives whatever created it, so creating one requires an
		// interactive, MFA-complete browser session and refuses any request
		// that authenticated with a bearer token, whatever its scope or
		// role. Otherwise revoking a leaked API token would leave the
		// agent it enrolled untouched. Listing and withdrawing stay
		// available to tokens with PermAgentsWrite.
		if _, err := requireInteractiveSession(ctx); err != nil {
			return nil, err
		}
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermAgentsWrite)
		if err != nil {
			return nil, err
		}
		zoneID, err := parseUUID(in.Body.ZoneID, "zone id")
		if err != nil {
			return nil, err
		}
		// The zone and the bound host must exist in this organization:
		// the registry does not hold either list (its own doc says so),
		// and a token minted against a stranger's zone would only fail at
		// enrollment time, on the host being installed.
		if err := requireZone(ctx, deps, scope.OrgID, zoneID); err != nil {
			return nil, err
		}
		input := agents.TokenInput{
			ZoneID: zoneID, NameHint: strings.TrimSpace(in.Body.NameHint),
			MaxUses: in.Body.MaxUses, CreatedBy: &scope.UserID,
		}
		if in.Body.HostID != "" {
			hostID, err := parseUUID(in.Body.HostID, "host id")
			if err != nil {
				return nil, err
			}
			if _, err := deps.Hosts.GetHost(ctx, scope.OrgID, hostID); err != nil {
				return nil, mapAgentsErr(ctx, err)
			}
			input.HostID = &hostID
		}
		minutes := in.Body.ExpiresInMinutes
		if minutes == 0 {
			minutes = defaultTokenMinutes
		}
		if minutes < 1 || minutes > maxTokenMinutes {
			return nil, huma.Error400BadRequest(fmt.Sprintf("expires_in_minutes must be between 1 and %d", maxTokenMinutes))
		}
		// The lifetime is a duration from now rather than a timestamp:
		// the manager's clock is the one the token is checked against, so
		// a browser's clock skew must not be able to mint a token that is
		// already expired (or valid far longer than the caller asked).
		input.ExpiresAt = time.Now().Add(time.Duration(minutes) * time.Minute)

		tok, err := deps.Agents.CreateToken(ctx, scope.OrgID, input)
		if err != nil {
			return nil, mapAgentsErr(ctx, err)
		}
		// Re-read the pending list to answer with the stored record: the
		// service hands back the token material only.
		record, err := findAgentToken(ctx, deps, scope.OrgID, tok.ID)
		if err != nil {
			return nil, mapAgentsErr(ctx, err)
		}
		setAuditObject(ctx, tok.ID.String(), "created an agent enrollment token")
		out := &agentTokenCreateOutput{}
		// AgentString, not String: the pxa1 prefix is what makes this an
		// agent token, and the agent's parser refuses a worker one.
		printed := enrolltoken.AgentString(tok)
		out.Body.TokenRecord, out.Body.Token = record, printed
		out.Body.InstallCommand = agentInstallCommand(deps, record.NameHint)
		out.Body.InstallCommandWindows = agentInstallCommandWindows(deps, record.NameHint)
		return out, nil
	}, func(o *huma.Operation) { o.DefaultStatus = http.StatusCreated }, withAudit("createAgentToken", "agent_enrollment"))

	huma.Delete(hapi, "/api/v1/orgs/{org}/agents/tokens/{id}", func(ctx context.Context, in *agentTokenIDInput) (*okOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermAgentsWrite)
		if err != nil {
			return nil, err
		}
		id, err := parseUUID(in.ID, "token id")
		if err != nil {
			return nil, err
		}
		if err := deps.Agents.RevokeToken(ctx, scope.OrgID, id); err != nil {
			return nil, mapAgentsErr(ctx, err)
		}
		setAuditObject(ctx, id.String(), "withdrew an agent enrollment token")
		return &okOutput{}, nil
	}, withAudit("withdrawAgentToken", "agent_enrollment"))
}

// requireZone refuses a zone that is not this organization's: 404, the
// same answer a zone of another organization gets, so the route cannot be
// used to probe for zone ids.
func requireZone(ctx context.Context, deps Deps, orgID, zoneID uuid.UUID) error {
	zones, err := deps.Hosts.ListZones(ctx, orgID)
	if err != nil {
		return mapAgentsErr(ctx, err)
	}
	for _, z := range zones {
		if z.ID == zoneID {
			return nil
		}
	}
	return huma.Error404NotFound("zone not found")
}

// findAgentToken reads back the token record just created. The create
// call returns the credential; the record the GUI lists comes from the
// same pending list every other read uses, so the two can never disagree.
func findAgentToken(ctx context.Context, deps Deps, orgID, id uuid.UUID) (agentTokenDTO, error) {
	list, err := deps.Agents.ListTokens(ctx, orgID)
	if err != nil {
		return agentTokenDTO{}, err
	}
	for _, t := range list {
		if t.ID == id {
			return toAgentTokenDTO(t), nil
		}
	}
	return agentTokenDTO{}, agents.ErrNotFound
}

func mapAgentsErr(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, agents.ErrInvalidInput):
		return huma.Error400BadRequest(err.Error())
	case errors.Is(err, agents.ErrNotFound), errors.Is(err, hosts.ErrNotFound):
		return huma.Error404NotFound("not found")
	case errors.Is(err, agents.ErrTokenConflict):
		return huma.Error409Conflict("a host with this name already exists")
	case errors.Is(err, agents.ErrTokenInvalid):
		return huma.Error404NotFound("not found")
	}
	slog.ErrorContext(ctx, "unmapped agents error", "err", err)
	return huma.Error500InternalServerError("internal error")
}
