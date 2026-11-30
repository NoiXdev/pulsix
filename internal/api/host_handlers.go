package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/hosts"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// zoneDTO is the wire shape of one zone.
type zoneDTO struct {
	ID        string  `json:"id"`
	Slug      string  `json:"slug"`
	Name      string  `json:"name"`
	BastionID *string `json:"bastion_id,omitempty"`
}

func toZoneDTO(z hosts.Zone) zoneDTO {
	return zoneDTO{ID: z.ID.String(), Slug: z.Slug, Name: z.Name, BastionID: optionalString(z.BastionID)}
}

type zoneCreateInput struct {
	Org  string `path:"org"`
	Body struct {
		// The pattern mirrors org_handlers.go's own slug rule
		// (orgCreateInput.Body.Slug): lowercase letters, digits and single
		// hyphens between segments.
		Slug string `json:"slug" minLength:"1" maxLength:"63" pattern:"^[a-z0-9]+(-[a-z0-9]+)*$"`
		Name string `json:"name" minLength:"1"`
	}
}

type zoneCreateOutput struct {
	Body struct {
		Zone zoneDTO `json:"zone"`
	}
}

type zoneListInput struct {
	Org string `path:"org"`
}

type zoneListOutput struct {
	Body struct {
		Zones []zoneDTO `json:"zones"`
	}
}

// hostDTO is the wire shape of one host.
type hostDTO struct {
	ID         string         `json:"id"`
	ZoneID     string         `json:"zone_id"`
	Name       string         `json:"name"`
	Address    string         `json:"address"`
	Managed    bool           `json:"managed"`
	Monitored  bool           `json:"monitored"`
	Facts      map[string]any `json:"facts"`
	LastSeenAt *time.Time     `json:"last_seen_at,omitempty"`
	CreatedAt  time.Time      `json:"created_at"`
	Revision   int64          `json:"revision" doc:"The host's revision; send it back as If-Match (quoted, like the ETag) on PATCH"`
	Kind       string         `json:"kind" enum:"server,client" doc:"server: expected to be on; client: may be off (a notebook, a desktop) and is not judged while its agent is offline"`
}

func toHostDTO(h hosts.Host) hostDTO {
	return hostDTO{
		ID: h.ID.String(), ZoneID: h.ZoneID.String(), Name: h.Name, Address: h.Address,
		Managed: h.Managed, Monitored: h.Monitored, Facts: h.Facts, LastSeenAt: h.LastSeenAt, CreatedAt: h.CreatedAt,
		Revision: h.Revision, Kind: string(h.Kind),
	}
}

// HostDTO is hostDTO under an exported name, for embedding only: huma skips an
// embedded field of an unexported type, so embedding hostDTO would drop every
// host field from the OpenAPI schema (encoding/json would still promote them).
type HostDTO = hostDTO

// hostListItemDTO is one host of a list answer: the host plus how many runs
// target it right now. GET /hosts/{id} answers the plain hostDTO.
type hostListItemDTO struct {
	HostDTO
	ActiveRuns int `json:"active_runs" doc:"Runs of this host that are queued, claimed, running or cancelling"`
}

// hostListItems maps hosts to list items and counts every host's live runs in
// one query for the whole page.
func hostListItems(ctx context.Context, deps Deps, orgID uuid.UUID, list []hosts.Host) ([]hostListItemDTO, error) {
	ids := make([]uuid.UUID, len(list))
	for i, h := range list {
		ids[i] = h.ID
	}
	counts, err := deps.Hosts.ActiveRuns(ctx, orgID, ids)
	if err != nil {
		return nil, mapHostsErr(ctx, err)
	}
	items := make([]hostListItemDTO, len(list))
	for i, h := range list {
		items[i] = hostListItemDTO{HostDTO: toHostDTO(h), ActiveRuns: counts[h.ID]}
	}
	return items, nil
}

// hostInputBody is the request body shared by host creation and full
// replacement (PATCH /hosts/{id}): every mutable field is required, not
// optional — a partial update that must not disturb fields it does not
// mention is exactly what PATCH /hosts/{id}/capabilities exists for
// instead (hostCapabilitiesInput below), matching
// hosts.Service.UpdateHost's own HostInput contract.
type hostInputBody struct {
	Name    string `json:"name" minLength:"1" maxLength:"254"`
	ZoneID  string `json:"zone_id" minLength:"1"`
	Address string `json:"address,omitempty"`
	// Managed and Monitored default to false when omitted — this is the
	// create/full-replace body (hosts.Service.CreateHost/UpdateHost's
	// HostInput), where "not mentioned" and "explicitly false" are the
	// same thing; PATCH /hosts/{id}/capabilities (hostCapabilitiesInput
	// below) is the route where that distinction matters, and there both
	// fields are pointers instead.
	Managed   bool `json:"managed,omitempty"`
	Monitored bool `json:"monitored,omitempty"`
	// Jump and Tags are the exception to "every field is required": each
	// is written with the host in one transaction when present and left
	// exactly as it is when omitted, so a client that does not edit them
	// cannot clear them by accident. Jump needs inventory.write on top of
	// hosts.write, the bar PUT /hosts/{id}/ssh sets.
	Jump *hostJumpBody `json:"jump,omitempty" doc:"The host's jump host; omitted leaves it (create: inherit). Needs inventory.write."`
	Tags *[]tagInput   `json:"tags,omitempty" doc:"Replaces the host's manual tags; omitted leaves them (create: none)."`
	// Kind is optional for the same reason (backlog 3.57): a client that
	// predates host kinds must not turn a client back into a server.
	Kind string `json:"kind,omitempty" enum:"server,client" doc:"server or client; omitted leaves it (create: server)."`
}

// hostJumpBody is a host's jump-host choice on the wire.
type hostJumpBody struct {
	Mode      string  `json:"mode" enum:"inherit,none,explicit"`
	BastionID *string `json:"bastion_id,omitempty" doc:"The jump host; required exactly when mode is explicit"`
}

func (b hostInputBody) toInput() (hosts.HostInput, error) {
	zoneID, err := uuid.Parse(b.ZoneID)
	if err != nil {
		return hosts.HostInput{}, huma.Error400BadRequest("invalid zone_id")
	}
	in := hosts.HostInput{Name: b.Name, Address: b.Address, ZoneID: zoneID, Managed: b.Managed, Monitored: b.Monitored, Kind: hosts.Kind(b.Kind)}
	if b.Jump != nil {
		bastionID, err := parseOptionalUUID(b.Jump.BastionID, "jump.bastion_id")
		if err != nil {
			return hosts.HostInput{}, err
		}
		in.Jump = &hosts.Jump{Mode: b.Jump.Mode, BastionID: bastionID}
	}
	if b.Tags != nil {
		tags := tagsFromBody(*b.Tags)
		in.Tags = &tags
	}
	return in, nil
}

// hostUpdateSummary is the audit summary of a PATCH: the host's name, and
// what else the body wrote with it — the jump host, the manual tags, the
// kind (server or client, which decides whether an offline agent alerts) —
// so the activity feed does not read like a plain edit when it was not.
func hostUpdateSummary(name string, in hosts.HostInput) string {
	s := "updated host " + name
	switch {
	case in.Jump != nil && in.Tags != nil:
		s += "; set its jump host and tags"
	case in.Jump != nil:
		s += "; set its jump host"
	case in.Tags != nil:
		s += "; set its tags"
	}
	if in.Kind != "" {
		s += "; set its kind to " + string(in.Kind)
	}
	return s
}

// authorizeHostWrite is requireOrg for POST and PATCH /hosts: hosts.write,
// plus inventory.write when the body sets the jump host (the permission of
// PUT /hosts/{id}/ssh, so this route is no back door around it).
func authorizeHostWrite(ctx context.Context, deps Deps, org string, body hostInputBody) (Scope, error) {
	scope, err := requireOrg(ctx, deps, org, tenancy.PermHostsWrite)
	if err != nil {
		return Scope{}, err
	}
	if body.Jump != nil && !tenancy.Allows(scope.Role, tenancy.PermInventoryWrite) {
		return Scope{}, huma.Error403Forbidden("insufficient role")
	}
	return scope, nil
}

type hostCreateInput struct {
	Org  string `path:"org"`
	Body hostInputBody
}

type hostCreateOutput struct {
	Body struct {
		Host hostDTO `json:"host"`
	}
}

type hostGetInput struct {
	Org string `path:"org"`
	ID  string `path:"id"`
}

type hostGetOutput struct {
	// ETag carries the host's revision so a client can send it back as
	// If-Match on the next write (backlog 1.31), the same way the
	// inventory routes do.
	ETag string `header:"ETag"`
	Body struct {
		Host hostDTO `json:"host"`
	}
}

type hostUpdateInput struct {
	Org     string `path:"org"`
	ID      string `path:"id"`
	IfMatch string `header:"If-Match" doc:"The host's ETag; required"`
	Body    hostInputBody
}

// hostListInput's Zone/Managed/Monitored are plain strings, not uuid.UUID/
// *bool: like orgActivityListInput (audit_handlers.go), huma validates the
// shape it can and the handler parses and rejects a malformed value with
// 400 itself, and an empty string unambiguously means "this filter is not
// set" for all three.
type hostListInput struct {
	Org       string `path:"org"`
	Zone      string `query:"zone"`
	Managed   string `query:"managed"`
	Monitored string `query:"monitored"`
	Q         string `query:"q"`
	// IDs reads exactly these hosts of the organization (repeat the
	// parameter; unknown and foreign ids are absent, more than
	// hosts.MaxListIDs is 422). In cursor mode they are all answered in one
	// page whatever limit says, so one request reads them all.
	IDs []string `query:"id,explode" doc:"Only these hosts; repeat the parameter, at most 500 (more is 422). Ids that name no host of the organization are absent. Without page they are all answered at once, limit ignored"`
	// ActiveRuns keeps hosts with (true) or without (false) a live run.
	ActiveRuns string `query:"active_runs" enum:"true,false"`
	Cursor     string `query:"cursor"`
	// Page switches the list to offset paging (see PageQuery); Sort is the
	// whitelist of hosts.Sort* keys, name ascending by default.
	PageQuery
	Sort string `query:"sort" enum:"name,zone,managed,monitored,last_seen,active_runs"`
	// Same bounds, same reasoning as alertListInput's own Limit
	// (backlog 4.40): hosts.clampLimit enforces exactly these, and 20
	// is hosts.DefaultListLimit, so an absent parameter is unchanged.
	Limit int `query:"limit" minimum:"1" maximum:"100" default:"20"`
}

type hostListOutput struct {
	Body struct {
		Hosts      []hostListItemDTO `json:"hosts"`
		NextCursor string            `json:"next_cursor" doc:"Empty in page mode"`
		Total      *int              `json:"total,omitempty" doc:"Hosts matching the filters; page mode only"`
	}
}

type hostCapabilitiesInput struct {
	Org  string `path:"org"`
	ID   string `path:"id"`
	Body struct {
		// Managed and Monitored are pointers: an omitted field must leave
		// that capability exactly as it was, never reset it to false — see
		// hosts.Service.SetCapabilities' own doc comment for why this is
		// what keeps the two capabilities genuinely independent.
		Managed   *bool `json:"managed,omitempty"`
		Monitored *bool `json:"monitored,omitempty"`
	}
}

// registerHostRoutes wires zones and hosts: GET/POST /orgs/{org}/zones,
// GET/POST /orgs/{org}/hosts, GET/PATCH/DELETE /orgs/{org}/hosts/{id}, and
// PATCH /orgs/{org}/hosts/{id}/capabilities. Every route resolves its scope
// through requireOrg — reads gated on tenancy.PermHostsRead, writes on
// tenancy.PermHostsWrite — the same shape every other org-scoped resource
// in this package uses, and it is mounted on the bearer-enabled
// *huma.Group in api.go alongside the organization/member/token/audit
// routes.
func registerHostRoutes(hapi huma.API, deps Deps) {
	huma.Post(hapi, "/api/v1/orgs/{org}/zones", func(ctx context.Context, in *zoneCreateInput) (*zoneCreateOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermHostsWrite)
		if err != nil {
			return nil, err
		}
		z, err := deps.Hosts.CreateZone(ctx, scope.OrgID, in.Body.Slug, in.Body.Name)
		if err != nil {
			return nil, mapHostsErr(ctx, err)
		}
		setAuditObject(ctx, z.ID.String(), "created zone "+z.Name)
		out := &zoneCreateOutput{}
		out.Body.Zone = toZoneDTO(z)
		return out, nil
	}, func(o *huma.Operation) { o.DefaultStatus = http.StatusCreated }, withAudit("createZone", "zone"))

	huma.Get(hapi, "/api/v1/orgs/{org}/zones", func(ctx context.Context, in *zoneListInput) (*zoneListOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermHostsRead)
		if err != nil {
			return nil, err
		}
		zones, err := deps.Hosts.ListZones(ctx, scope.OrgID)
		if err != nil {
			return nil, mapHostsErr(ctx, err)
		}
		out := &zoneListOutput{}
		out.Body.Zones = make([]zoneDTO, len(zones))
		for i, z := range zones {
			out.Body.Zones[i] = toZoneDTO(z)
		}
		return out, nil
	})

	huma.Post(hapi, "/api/v1/orgs/{org}/hosts", func(ctx context.Context, in *hostCreateInput) (*hostCreateOutput, error) {
		scope, err := authorizeHostWrite(ctx, deps, in.Org, in.Body)
		if err != nil {
			return nil, err
		}
		hostIn, err := in.Body.toInput()
		if err != nil {
			return nil, err
		}
		h, err := deps.Hosts.CreateHostBy(ctx, scope.OrgID, hostIn, changeActor(scope))
		if err != nil {
			return nil, mapHostsErr(ctx, err)
		}
		setAuditObject(ctx, h.ID.String(), "created host "+h.Name)
		out := &hostCreateOutput{}
		out.Body.Host = toHostDTO(h)
		return out, nil
	}, func(o *huma.Operation) { o.DefaultStatus = http.StatusCreated }, withAudit("createHost", "host"))

	huma.Get(hapi, "/api/v1/orgs/{org}/hosts", func(ctx context.Context, in *hostListInput) (*hostListOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermHostsRead)
		if err != nil {
			return nil, err
		}
		filter, err := parseHostListFilter(in.Zone, in.Managed, in.Monitored, in.Q, in.ActiveRuns)
		if err != nil {
			return nil, err
		}
		if filter.IDs, err = parseHostIDs(in.IDs); err != nil {
			return nil, err
		}
		page, err := pageOf(in.PageQuery, in.Sort, in.Cursor, hosts.SortName, false)
		if err != nil {
			return nil, err
		}
		var list []hosts.Host
		out := &hostListOutput{}
		if page != nil {
			var total int
			if list, total, err = deps.Hosts.ListHostsPage(ctx, scope.OrgID, filter, *page); err != nil {
				return nil, mapHostsErr(ctx, err)
			}
			out.Body.Total = &total
		} else if list, out.Body.NextCursor, err = deps.Hosts.ListHosts(ctx, scope.OrgID, filter, in.Cursor, in.Limit); err != nil {
			return nil, mapHostsErr(ctx, err)
		}
		if out.Body.Hosts, err = hostListItems(ctx, deps, scope.OrgID, list); err != nil {
			return nil, err
		}
		return out, nil
	})

	huma.Get(hapi, "/api/v1/orgs/{org}/hosts/{id}", func(ctx context.Context, in *hostGetInput) (*hostGetOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermHostsRead)
		if err != nil {
			return nil, err
		}
		id, err := uuid.Parse(in.ID)
		if err != nil {
			return nil, huma.Error400BadRequest("invalid host id")
		}
		h, err := deps.Hosts.GetHost(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapHostsErr(ctx, err)
		}
		out := &hostGetOutput{ETag: revisionETag(h.Revision)}
		out.Body.Host = toHostDTO(h)
		return out, nil
	})

	huma.Patch(hapi, "/api/v1/orgs/{org}/hosts/{id}", func(ctx context.Context, in *hostUpdateInput) (*hostGetOutput, error) {
		scope, err := authorizeHostWrite(ctx, deps, in.Org, in.Body)
		if err != nil {
			return nil, err
		}
		id, err := uuid.Parse(in.ID)
		if err != nil {
			return nil, huma.Error400BadRequest("invalid host id")
		}
		rev, err := requireIfMatch(in.IfMatch)
		if err != nil {
			return nil, err
		}
		hostIn, err := in.Body.toInput()
		if err != nil {
			return nil, err
		}
		h, err := deps.Hosts.UpdateHostBy(ctx, scope.OrgID, id, rev, hostIn, changeActor(scope))
		if err != nil {
			return nil, mapHostsErr(ctx, err)
		}
		setAuditObject(ctx, h.ID.String(), hostUpdateSummary(h.Name, hostIn))
		out := &hostGetOutput{ETag: revisionETag(h.Revision)}
		out.Body.Host = toHostDTO(h)
		return out, nil
	}, withAudit("updateHost", "host"))

	huma.Delete(hapi, "/api/v1/orgs/{org}/hosts/{id}", func(ctx context.Context, in *hostGetInput) (*okOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermHostsWrite)
		if err != nil {
			return nil, err
		}
		id, err := uuid.Parse(in.ID)
		if err != nil {
			return nil, huma.Error400BadRequest("invalid host id")
		}
		if err := deps.Hosts.DeleteHost(ctx, scope.OrgID, id); err != nil {
			return nil, mapHostsErr(ctx, err)
		}
		setAuditObject(ctx, id.String(), "deleted host")
		return &okOutput{}, nil
	}, withAudit("deleteHost", "host"))

	huma.Patch(hapi, "/api/v1/orgs/{org}/hosts/{id}/capabilities", func(ctx context.Context, in *hostCapabilitiesInput) (*hostGetOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermHostsWrite)
		if err != nil {
			return nil, err
		}
		id, err := uuid.Parse(in.ID)
		if err != nil {
			return nil, huma.Error400BadRequest("invalid host id")
		}
		h, err := deps.Hosts.SetCapabilitiesBy(ctx, scope.OrgID, id, in.Body.Managed, in.Body.Monitored, changeActor(scope))
		if err != nil {
			return nil, mapHostsErr(ctx, err)
		}
		setAuditObject(ctx, h.ID.String(), "updated capabilities for host "+h.Name)
		out := &hostGetOutput{ETag: revisionETag(h.Revision)}
		out.Body.Host = toHostDTO(h)
		return out, nil
	}, withAudit("setHostCapabilities", "host"))
}

// parseHostIDs reads the repeated id parameter: a malformed id is 400 like
// the other filters, more than hosts.MaxListIDs id parameters (repeats counted) is 422.
func parseHostIDs(raw []string) ([]uuid.UUID, error) {
	if len(raw) > hosts.MaxListIDs {
		return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("at most %d ids", hosts.MaxListIDs))
	}
	ids := make([]uuid.UUID, 0, len(raw))
	for _, s := range raw {
		id, err := uuid.Parse(s)
		if err != nil {
			return nil, huma.Error400BadRequest("invalid id")
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// parseHostListFilter turns the list route's string-typed query parameters
// into a hosts.ListFilter, rejecting a malformed zone id or managed/
// monitored value with 400 rather than letting it silently match nothing —
// the same contract parseActivityFilter gives its own optional filters
// (audit_handlers.go).
func parseHostListFilter(zoneStr, managedStr, monitoredStr, query, activeRunsStr string) (hosts.ListFilter, error) {
	f := hosts.ListFilter{Query: query}
	if zoneStr != "" {
		id, err := uuid.Parse(zoneStr)
		if err != nil {
			return hosts.ListFilter{}, huma.Error400BadRequest("invalid zone")
		}
		f.ZoneID = &id
	}
	if managedStr != "" {
		b, err := strconv.ParseBool(managedStr)
		if err != nil {
			return hosts.ListFilter{}, huma.Error400BadRequest("invalid managed: must be true or false")
		}
		f.Managed = &b
	}
	if monitoredStr != "" {
		b, err := strconv.ParseBool(monitoredStr)
		if err != nil {
			return hosts.ListFilter{}, huma.Error400BadRequest("invalid monitored: must be true or false")
		}
		f.Monitored = &b
	}
	if activeRunsStr != "" {
		b, err := strconv.ParseBool(activeRunsStr)
		if err != nil {
			return hosts.ListFilter{}, huma.Error400BadRequest("invalid active_runs: must be true or false")
		}
		f.ActiveRuns = &b
	}
	return f, nil
}

// mapHostsErr converts hosts package errors to HTTP errors, the same shape
// mapTenancyErr and mapTokenErr give their own packages' sentinels:
// anything not recognized is logged server-side and replaced with a
// generic 500 rather than ever reaching the client. hosts.ErrInvalidCursor
// is the one error a caller can actually cause via a tampered or malformed
// ?cursor= value — the same 400 mapAuditErr already gives audit.ErrInvalidCursor
// for the identical case on the activity feed (Task 13 fix round 1, finding
// 1: this case was previously missing, so a garbage cursor fell through to
// the default branch and answered 500).
func mapHostsErr(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, hosts.ErrInvalidInput):
		return huma.Error400BadRequest(err.Error())
	case errors.Is(err, hosts.ErrRevisionMismatch):
		// Someone else saved first. 412, not 404 — the host is there, the
		// caller's view of it is not current (backlog 1.31).
		return huma.Error412PreconditionFailed("the host changed since you loaded it; reload and try again")
	case errors.Is(err, hosts.ErrJumpHostNotFound):
		// Before ErrNotFound, which it wraps: a missing jump host and a
		// missing host are different mistakes of the caller.
		return huma.Error404NotFound("jump host not found")
	case errors.Is(err, hosts.ErrNotFound):
		return huma.Error404NotFound("not found")
	case errors.Is(err, hosts.ErrNameTaken):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, hosts.ErrAwaitingApproval):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, hosts.ErrAssistantConnection):
		return huma.Error403Forbidden(err.Error())
	case errors.Is(err, hosts.ErrInvalidCursor):
		return huma.Error400BadRequest("invalid cursor")
	default:
		slog.ErrorContext(ctx, "unmapped hosts error", "err", err)
		return huma.Error500InternalServerError("internal error")
	}
}
