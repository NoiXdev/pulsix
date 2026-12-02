package api

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checkplugins"
	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/items"
	"github.com/noixdev/pulsix/internal/probes"
	"github.com/noixdev/pulsix/internal/rules"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// The host page's monitoring section (v0.3b-1, spec "API and permissions"
// and "GUI"): which checks actually apply to this host and where each came
// from, the latest value or collection error per metric, and the bucketed
// series behind a graph.

// staleIntervals is how many of a check's own intervals may pass before its
// latest value is shown as stale rather than current (spec's GUI section:
// "an entry older than three intervals"). Three, not one, because a single
// late flush — a slow agent, a reconnect replaying its ring — is normal and
// must not paint a healthy fleet amber.
const staleIntervals = 3

// The ranges a graph may ask for, and how many buckets each is
// downsampled into server-side. The bucket counts are chosen so one point
// lands on a readable grid — a minute over an hour, ten minutes over a
// day, an hour over a week — rather than to fill a particular pixel width,
// which the browser does not report and the API must not guess.
var metricRanges = map[string]metricRangeSpec{
	"1h":  {time.Hour, 60},
	"24h": {24 * time.Hour, 144},
	"7d":  {7 * 24 * time.Hour, 168},
	// 30 d and 90 d (backlog 3.15) keep the week's bucket count, so a
	// 90-day answer is no larger than a week's; the buckets are 4.3 h and
	// 12.9 h wide. The graph offers them only within the org's retention.
	"30d": {30 * 24 * time.Hour, 168},
	"90d": {90 * 24 * time.Hour, 168},
}

// metricRangeSpec is one graph range: its window and bucket count.
type metricRangeSpec struct {
	window  time.Duration
	buckets int
}

// metricRangeNames lists the accepted ranges for a refusal message, in the
// order an operator sees them in the GUI.
var metricRangeNames = []string{"1h", "24h", "7d", "30d", "90d"}

type hostCheckValueDTO struct {
	Item   string    `json:"item" doc:"The mount or unit this value is for; empty for a whole-host metric"`
	Metric string    `json:"metric"`
	Value  *float64  `json:"value,omitempty" doc:"Set for a numeric metric"`
	Label  string    `json:"label,omitempty" doc:"Set for a discrete metric, e.g. a service state"`
	Error  string    `json:"error,omitempty" doc:"Set when collection failed, or when a stored value is not a finite number within ±1e100 (it is then left out); value and label are then both absent"`
	At     time.Time `json:"at" doc:"When this reading was taken: the agent's own timestamp for a check the agent runs, the Pulsix server's clock for a synthetic check the server probes itself"`
	Stale  bool      `json:"stale" doc:"No reading for more than three of the check's intervals"`
	// State, Since and Flapping are the rule engine's own verdict on this
	// tuple (v0.3b-2 Task 11), additive to the v0.3b-1 fields above: every
	// one of them keeps reporting exactly what it always did.
	//
	// State is deliberately nullable rather than defaulting to "ok": a
	// state is a statement about something observed (the design's own
	// principle, v0.3b-2 spec), so a tuple check_states carries no row for
	// — never evaluated, or its check no longer resolves an interval, a
	// deleted or disabled check whose row Task 8's evaluator leaves
	// untouched rather than deletes — reports null, not a fabricated
	// health nobody established. No omitempty: the field is always
	// present, explicitly null rather than silently missing, so the SPA
	// can render "not yet evaluated" without guessing whether the server
	// simply left the key out.
	State *string `json:"state" enum:"ok,warn,crit,unknown" doc:"null when this tuple has never been evaluated, or its check no longer resolves an interval"`
	// Since is absent exactly when State is null.
	Since *time.Time `json:"since,omitempty" doc:"When the current state began; absent when state is null"`
	// Flapping is always present, false (never true) exactly when State is
	// null — there is nothing to flap on a tuple with no state.
	Flapping bool `json:"flapping" doc:"This tuple changed state five or more times in the last 30 minutes"`
	// EvaluatedAt and StateStale are backlog 3.36: samples kept arriving
	// (Stale above stays false) is not the same question as "is the rule
	// engine still judging them" — a ticker that stopped, or a batch that
	// keeps missing its deadline, leaves the last verdict exactly as it was
	// the moment evaluation stopped, with nothing before this pair to say
	// so. EvaluatedAt is absent exactly when State is null, the same shape
	// Since already has, for display ("judged 4 minutes ago"); StateStale
	// mirrors Stale's own name and computation — three of the check's own
	// intervals — but against EvaluatedAt rather than the reading's own At,
	// and like Flapping it is always present, false (never true) exactly
	// when State is null. Computed here, not in the SPA: only the server
	// knows the check's resolved interval, and re-deriving the three-
	// interval rule client-side would be a second copy of a rule that
	// already lives in Go (toHostCheckDTO's own Stale computation below).
	EvaluatedAt *time.Time `json:"evaluated_at,omitempty" doc:"When the rule engine last judged this tuple; absent when state is null"`
	StateStale  bool       `json:"state_stale" doc:"Evaluated more than three of the check's own intervals ago; mirrors stale, but for the verdict rather than the reading"`
	// Ignored is v0.3b-3's own addition, additive like State/Since/Flapping
	// above: every existing field keeps its name and meaning. It reports
	// whether an item decision currently keeps this tuple from being
	// judged, resolved through items.Decide — the exact function the
	// evaluation ticker runs — rather than read off State: Apply deletes
	// an ignored tuple's check_states row (its own doc comment says why),
	// so a null State means both "never evaluated" and "being ignored",
	// two different statements this field tells apart. Measurement
	// continues regardless of this flag — ignoring never touches what the
	// agent is asked to collect.
	//
	// It is reported for an ITEM-LESS metric too (cpu, memory), which it
	// was not before backlog 3.45: items.Match("*", "") is true, so a
	// host-scoped glob over check_key cpu really does stop cpu.used_pct
	// being judged — the evaluation path has always treated it that way,
	// and this field claiming otherwise made an operator's own silencing
	// invisible here.
	Ignored bool `json:"ignored" doc:"An item decision currently keeps this tuple from being judged; measurement continues regardless"`
	// DecidedBy is the decision that produced Ignored — the same
	// items.Decide resolution, from the same read, so the two can never
	// disagree. Absent when nothing decides this tuple (the default,
	// watch) — including for an item-less metric, which a glob decision
	// can now be reported as governing (see Ignored, backlog 3.45).
	//
	// It is here rather than left to GET /hosts/{id}/items because the
	// row's Ignore/Watch button has to know whether a decision it could
	// have written itself already governs the item: a host-scoped exact
	// decision is flipped with a PUT, while a plain second POST loses the
	// older-created_at tie-break to the first and dies on arrival,
	// silently. Reading that from the items route made it a second,
	// independently-timed read of a different table — check_items, which
	// discovery only fills on the next evaluation pass — so for up to a
	// tick (or for ever, if that request failed) the row knew it was
	// ignored but not by what, and the button issued POSTs that could
	// never win. Same read, same resolution, one answer.
	DecidedBy *itemDecisionDTO `json:"decided_by,omitempty" doc:"The decision that produced ignored; absent when none matched"`
	// Vanished is backlog 3.88's, additive like every field above: the
	// check keeps reporting on this value's item, just not this metric
	// any more (rules.Vanished, the very function rule loading takes the
	// tuple out of the evaluation with). Stale says "nothing arrived";
	// vanished says "the rest of the item arrived without it", which is
	// why a vanished value no longer counts towards the host's state and
	// its stored verdict, if any, is a leftover. Only an error-free
	// reading of the item counts as its newest: an error proves the
	// collection ran, not that the item's other metrics stopped. Never set
	// on a disabled check, which nothing evaluates.
	Vanished bool `json:"vanished" doc:"The check still reports on this value's item but no longer this metric: the item's newest reading without an error (a value or a label) is more than three of the check's intervals newer. Not judged any more; its state, if present, is a leftover. Always false on a disabled check"`
	// HeldWhile is backlog 3.9b's ruling, additive like every field above:
	// the item reads a state in which the agent reports nothing but that
	// state (a disk it leaves asleep, an exported pool), so this metric is
	// held — its last reading and verdict stand, unjudged, its alert stays
	// as it was, and neither is stale — until the item leaves the state.
	HeldWhile string `json:"held_while,omitempty" doc:"The state of this value's item it waits on, e.g. standby for a sleeping disk or EXPORTED for an exported pool: while the item reads it, the agent reports nothing else for the item, so this value and its verdict are kept as they were, not judged and never stale. Absent otherwise"`
}

type hostCheckDTO struct {
	// DefinitionID is absent for a check defined in the host's agent.yaml
	// (backlog 3.5a): no definition stands behind it.
	DefinitionID string `json:"definition_id,omitempty" doc:"The winning definition; absent for a check defined on the host (source local)"`
	Key          string `json:"key"`
	// Plugin is a closed set here, unlike checkDefinitionBody's own
	// write-side field (which internal/checks validates and answers for,
	// so huma must not answer first with different wording). On this read
	// path nothing is validated and the enum is what the GUI needs: it
	// decides from the plugin whether a metric of this check has a series
	// behind it at all, which the latest value cannot answer while
	// collection is failing — an error row carries neither value nor
	// label (migration 00044's CHECK).
	Plugin          checkPluginName     `json:"plugin"`
	Params          map[string]any      `json:"params"`
	IntervalSeconds int                 `json:"interval_seconds"`
	Enabled         bool                `json:"enabled" doc:"false means the winning scope turned this check off; it is listed so the GUI can show where"`
	Origin          string              `json:"origin" enum:"seed,custom,shared,local" doc:"local for a check defined in the host's agent.yaml, which the GUI cannot edit, disable or override"`
	Source          string              `json:"source" enum:"org,group,host,local" doc:"The scope the winning definition is bound at; local for a check defined in the host's agent.yaml"`
	SourceID        string              `json:"source_id,omitempty" doc:"The group or host it is bound to; absent for an organization-bound check"`
	SourceName      string              `json:"source_name,omitempty"`
	Values          []hostCheckValueDTO `json:"values"`
	// MissingSecret is checks.MissingSecret's warning (backlog 3.5): the
	// secret this check names that is not where its plugin looks — the
	// host's agent report for an agent plugin, the organization's secret
	// store for a probe (backlog 3.13d).
	MissingSecret string `json:"missing_secret,omitempty" doc:"The secret this check's secret parameter names that is not available to it. For a check the host's agent runs: the agent did not report it in its last heartbeat, and fails the check with \"secret <name> is not defined in agent.yaml\" until it is added. For a check probed from the manager: the organization's secret store holds no secret of that name, and every probe fails until one is stored. Absent when the check names no secret, the secret is there, the check is disabled, or (for a check the agent runs) the agent's report is unknown"`
	// Vantages and FailPolicy are backlog 3.13a's, set only for an enabled
	// synthetic check with vantage groups and left out otherwise, so every
	// other check reads exactly as before. Vantages is a pointer so such a
	// check with no expected vantage at all still says so with [].
	Vantages   *[]hostCheckVantageDTO `json:"vantages,omitempty" doc:"The vantage points this check is probed from, in the order its combined verdict picks a representative: the Pulsix server when it probes, then the assigned agents by host name. Present only for a check with vantage groups"`
	FailPolicy string                 `json:"fail_policy,omitempty" enum:"any,majority,all" doc:"When the check as a whole is down: any, a majority, or all of the vantage points with a result say down. Present only for a check with vantage groups"`
	// Nested monitoring groups (backlog 4.1b): where a group's definition
	// sits, what it overrode and whether it won only by the fallback.
	SourcePath []string                `json:"source_path,omitempty" doc:"For a group-bound check: the group's ancestors and the group itself, root first"`
	Overrides  []groupDefinitionRefDTO `json:"overrides,omitempty" doc:"The ancestor groups' definitions of this key the winning group's definition overrode"`
	Conflict   []groupDefinitionRefDTO `json:"conflict,omitempty" doc:"Set when groups of equal priority define this key differently and the older group won only by that: every tied definition, the winner first"`
}

// groupDefinitionRefDTO is a group-bound check definition with its group's
// path.
type groupDefinitionRefDTO struct {
	DefinitionID    string         `json:"definition_id"`
	GroupID         string         `json:"group_id"`
	GroupPath       []string       `json:"group_path" doc:"The group's ancestors and the group itself, root first"`
	IntervalSeconds int            `json:"interval_seconds"`
	Enabled         bool           `json:"enabled"`
	Params          map[string]any `json:"params"`
}

func toGroupDefinitionRefs(defs []checks.Definition, paths map[uuid.UUID][]string) []groupDefinitionRefDTO {
	if len(defs) == 0 {
		return nil
	}
	out := make([]groupDefinitionRefDTO, 0, len(defs))
	for _, d := range defs {
		ref := groupDefinitionRefDTO{DefinitionID: d.ID.String(), IntervalSeconds: int(d.Interval / time.Second), Enabled: d.Enabled, Params: d.Params, GroupPath: []string{}}
		if ref.Params == nil {
			ref.Params = map[string]any{}
		}
		if d.GroupID != nil {
			ref.GroupID = d.GroupID.String()
			if p := paths[*d.GroupID]; p != nil {
				ref.GroupPath = p
			}
		}
		out = append(out, ref)
	}
	return out
}

type hostChecksOutput struct {
	Body struct {
		HostID string `json:"host_id"`
		// Monitored is the host's own flag, reported explicitly because
		// the effective set does not depend on it: a host that is not
		// monitored still resolves its bindings to a definite winner per
		// key, but no agent ever runs them. Without this flag an
		// unmonitored host would be indistinguishable from one nobody has
		// configured a check for, and the page would say "no checks" about
		// a host that is simply not being watched.
		Monitored bool           `json:"monitored"`
		Checks    []hostCheckDTO `json:"checks"`
		// ClockOffsetSeconds is how far this host's clock ran behind the
		// manager's when its last readings were ingested — positive means
		// behind, so its readings look older than they are.
		//
		// It is here because `stale` alone cannot be acted on. A host
		// four minutes behind has every reading accepted (ingest's
		// plausibility window is an hour wide, for replay) and every
		// reading badged stale (three of the check's intervals, 180 s for
		// the seed checks), for ever, while the agent is connected and
		// perfectly healthy. Without this an operator cannot tell that
		// from a host that stopped reporting, and the remedies — NTP
		// there, look at the agent here — have nothing in common.
		//
		// Absent when this manager process has no measurement: it is
		// taken at ingest and kept in memory (internal/checks/skew.go),
		// so an agent whose stream lives on another manager, or one that
		// has not reported since this process started, reports nothing
		// rather than a made-up zero.
		ClockOffsetSeconds *float64 `json:"clock_offset_seconds,omitempty"`
	}
}

type hostMetricsInput struct {
	Org    string `path:"org"`
	ID     string `path:"id"`
	Check  string `query:"check" doc:"The check key, as reported by GET /hosts/{id}/checks"`
	Item   string `query:"item" doc:"The mount or unit; omit for a whole-host metric"`
	Metric string `query:"metric"`
	Range  string `query:"range" doc:"One of 1h, 24h, 7d, 30d, 90d"`
	// Vantage is backlog 3.13a's: one vantage point's own series instead
	// of the check's combined one.
	Vantage string `query:"vantage" doc:"Read one vantage point's samples of a check probed from several: manager, or the probing agent's host id (lower case); omit for the check's combined series"`
}

type metricPointDTO struct {
	At    time.Time `json:"at"`
	Value float64   `json:"value"`
}

type hostMetricsOutput struct {
	Body struct {
		Check  string           `json:"check"`
		Item   string           `json:"item"`
		Metric string           `json:"metric"`
		Range  string           `json:"range"`
		From   time.Time        `json:"from"`
		To     time.Time        `json:"to"`
		Points []metricPointDTO `json:"points"`
	}
}

// registerHostCheckRoutes wires the per-host monitoring reads.
func registerHostCheckRoutes(hapi huma.API, deps Deps) {
	huma.Get(hapi, "/api/v1/orgs/{org}/hosts/{id}/checks", func(ctx context.Context, in *checkIDInput) (*hostChecksOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermChecksRead)
		if err != nil {
			return nil, err
		}
		hostID, err := parseUUID(in.ID, "host id")
		if err != nil {
			return nil, err
		}
		// The host itself, first: an id from another organization must
		// read as "no such host" rather than as an empty effective set,
		// which would confirm the id exists somewhere.
		host, err := deps.Hosts.GetHost(ctx, scope.OrgID, hostID)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		detail, err := deps.Checks.EffectiveHostDetail(ctx, scope.OrgID, hostID)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		effective := make([]checks.Definition, len(detail))
		for i, d := range detail {
			effective[i] = d.Definition
		}
		paths, err := deps.Checks.GroupPaths(ctx, scope.OrgID)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		current, err := deps.Checks.CurrentForHost(ctx, scope.OrgID, hostID)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		groupNames, err := monitoringGroupNames(ctx, deps, scope.OrgID)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		// One resolution serves both what the tuple states are filtered
		// by and the checks defined on the host (Local), listed below.
		resolved, err := deps.Checks.ResolveHostWithLocal(ctx, scope.OrgID, hostID)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		statesByTuple, err := currentTupleStates(ctx, deps, scope.OrgID, hostID, resolvedKeysOf(resolved))
		if err != nil {
			// currentTupleStates already maps and logs its own failure
			// (rules.StateStore's, not a checks one) — see its own doc
			// comment — so the error it returns is already the response
			// this route should give, not a raw error for mapChecksErr to
			// relabel as a checks failure.
			return nil, err
		}
		ignored, err := hostIgnoredItems(ctx, deps, scope.OrgID, hostID, current, resolved)
		if err != nil {
			return nil, err
		}
		reported, err := deps.Agents.SecretsByHost(ctx, scope.OrgID, hostID)
		if err != nil {
			return nil, mapAgentsErr(ctx, err)
		}
		known := checks.KnownSecrets{Agent: checks.AgentSecrets{Known: reported.Known, Names: reported.Names}}
		if checks.NeedOrgSecretNames(effective) {
			if known.Org, err = deps.OrgSecrets.Names(ctx, scope.OrgID); err != nil {
				return nil, mapOrgSecretsErr(ctx, err)
			}
		}
		vantages, err := hostVantages(ctx, deps, scope.OrgID, hostID, resolved.Synthetic)
		if err != nil {
			return nil, err
		}

		out := &hostChecksOutput{}
		out.Body.HostID = hostID.String()
		out.Body.Monitored = host.Monitored
		if offset, ok := deps.Checks.ClockOffset(hostID); ok {
			seconds := offset.Offset.Seconds()
			out.Body.ClockOffsetSeconds = &seconds
		}
		out.Body.Checks = make([]hostCheckDTO, 0, len(effective)+len(resolved.Local))
		byKey := currentByKey(current)
		now := time.Now()
		// The resolver keeps a local check only where no enabled definition
		// has its key, so a definition with a local check's key here is a
		// disabled one from before the local- reservation: the agent runs
		// its own check under that key, and the page says so with the local
		// row below instead of the definition's.
		local := make(map[string]bool, len(resolved.Local))
		for _, r := range resolved.Local {
			local[r.Key] = true
		}
		for _, det := range detail {
			d := det.Definition
			if local[d.Key] {
				continue
			}
			dto := toHostCheckDTO(d, stillAsked(d.AsksForItem, d.AsksForMetric, d.HeldOn, byKey[d.Key]), groupNames, host.Name, now, statesByTuple, ignored)
			if d.BindingKind == checks.BindingGroup && d.GroupID != nil {
				dto.SourcePath = paths[*d.GroupID]
			}
			dto.Overrides, dto.Conflict = toGroupDefinitionRefs(det.Overrides, paths), toGroupDefinitionRefs(det.Conflict, paths)
			dto.MissingSecret = checks.MissingSecret(d.Plugin, d.Params, d.Enabled, known)
			if d.Enabled {
				hostCheckVantages(&dto, vantages, statesByTuple)
			}
			out.Body.Checks = append(out.Body.Checks, dto)
		}
		// The checks defined in the host's agent.yaml (backlog 3.5a), after
		// the definitions and in key order (Local's own).
		for _, r := range resolved.Local {
			dto := toLocalHostCheckDTO(r, stillAsked(r.AsksForItem, r.AsksForMetric, r.HeldOn, byKey[r.Key]), now, statesByTuple, ignored)
			dto.MissingSecret = checks.MissingSecret(r.Plugin, r.Params, true, known)
			out.Body.Checks = append(out.Body.Checks, dto)
		}
		return out, nil
	})

	huma.Get(hapi, "/api/v1/orgs/{org}/hosts/{id}/metrics", func(ctx context.Context, in *hostMetricsInput) (*hostMetricsOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermChecksRead)
		if err != nil {
			return nil, err
		}
		hostID, err := parseUUID(in.ID, "host id")
		if err != nil {
			return nil, err
		}
		checkKey, metric := strings.TrimSpace(in.Check), strings.TrimSpace(in.Metric)
		if checkKey == "" || metric == "" {
			return nil, huma.Error400BadRequest("check and metric are required")
		}
		spec, ok := metricRanges[in.Range]
		if !ok {
			return nil, huma.Error400BadRequest("range must be one of " + strings.Join(metricRangeNames, ", "))
		}
		if in.Vantage != "" && !probes.IsVantage(in.Vantage) {
			return nil, huma.Error400BadRequest("vantage must be manager or a host id in lower case")
		}
		if _, err := deps.Hosts.GetHost(ctx, scope.OrgID, hostID); err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		// A graph is a line through numbers. The store's series query
		// scans value as a float, so asking it for a discrete metric —
		// a service's active/failed state — fails deep inside the scan
		// with a message about column types that says nothing an operator
		// could act on. The host's own current values are what distinguish
		// the two (exactly one of value and label is ever set), so the
		// refusal happens here, in the caller's own terms, before the
		// service is reached at all.
		current, err := deps.Checks.CurrentForHost(ctx, scope.OrgID, hostID)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		if err := requireNumericMetric(current, checkKey, in.Item, metric); err != nil {
			return nil, err
		}

		to := time.Now()
		from := to.Add(-spec.window)
		var series checks.Series
		if in.Vantage != "" {
			series, err = vantageSeries(ctx, deps, scope.OrgID, hostID, checkKey, in.Vantage, in.Item, metric, from, to, spec.buckets)
			if err != nil {
				return nil, err
			}
		} else if series, err = deps.Checks.SeriesForHost(ctx, scope.OrgID, hostID, checkKey, in.Item, metric, from, to, spec.buckets); err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		out := &hostMetricsOutput{}
		out.Body.Check, out.Body.Item, out.Body.Metric = checkKey, in.Item, metric
		out.Body.Range, out.Body.From, out.Body.To = in.Range, from, to
		out.Body.Points = make([]metricPointDTO, 0, len(series.Points))
		for _, p := range series.Points {
			if checks.ValueProblem(p.Value) != "" {
				continue // stored before ingest refused it (backlog 3.11c)
			}
			out.Body.Points = append(out.Body.Points, metricPointDTO{At: p.At, Value: p.Value})
		}
		return out, nil
	})
	registerHostMetricItemsRoute(hapi, deps) // GET .../metrics/items (backlog 3.164)
}

// requireNumericMetric refuses a metric this host has never reported (404 —
// there is nothing to graph, and the caller most likely mistyped a key or
// an item) and one it reports as a label (400, naming the label, since no
// spelling of the request would make that metric a series).
//
// A current row has three shapes, not two, and the third is the one that
// used to fall through here as "numeric, go ahead": a collection error
// carries NEITHER value nor label, so testing only for a label let a
// discrete metric reach the series query the moment its last reading
// failed. Two ordinary ingests on the seeded service check — a state
// reading, then a collection failure — were enough, and the request came
// back 500 (filed as backlog 3.29, closed by this change). An error row
// says nothing about the metric's type, so this cannot decide from it;
// what it CAN do is say so explicitly rather than by omission, and let
// the store answer. The store
// filters NULL values out of the series (see the SeriesForHost query), so
// the answer is an empty series for a discrete metric and the real
// history for a numeric one whose latest reading happened to fail — which
// is exactly the case the host page's graph affordance survives.
func requireNumericMetric(current []checks.Current, checkKey, item, metric string) error {
	for _, c := range current {
		if c.CheckKey != checkKey || c.Item != item || c.Metric != metric {
			continue
		}
		switch {
		case c.Label != nil:
			return huma.Error400BadRequest(fmt.Sprintf(
				"metric %q of check %q is a discrete value (%q), not a number; only numeric metrics have a graph",
				metric, checkKey, *c.Label))
		case c.Value != nil:
			return nil // numeric, and known to be
		default:
			// Neither: collection failed and the row records only that.
			// Undecidable here, and deliberately not refused — see above.
			return nil
		}
	}
	return huma.Error404NotFound(fmt.Sprintf("host has no metric %q for check %q", metric, checkKey))
}

// currentByKey groups a host's latest values by the check key that
// produced them, each group sorted by item then metric so the GUI renders
// a stable order. Values whose key is not in the effective set — a check
// deleted or rebound since it last reported — are simply never looked up:
// this view answers "what runs on this host and what is it saying", not
// "everything this host has ever reported".
//
// The same question one level down is stillAsked's: a key can still be
// effective while one of its items no longer is.
func currentByKey(current []checks.Current) map[string][]checks.Current {
	byKey := map[string][]checks.Current{}
	for _, c := range current {
		byKey[c.CheckKey] = append(byKey[c.CheckKey], c)
	}
	for _, group := range byKey {
		sort.Slice(group, func(i, j int) bool {
			if group[i].Item != group[j].Item {
				return group[i].Item < group[j].Item
			}
			return group[i].Metric < group[j].Metric
		})
	}
	return byKey
}

func toHostCheckDTO(d checks.Definition, values []askedValue, groupNames map[string]string, hostName string, now time.Time, states map[rules.Tuple]rules.TupleState, ignored map[ignoredKey]items.Resolution) hostCheckDTO {
	params := d.Params
	if params == nil {
		params = map[string]any{}
	}
	dto := hostCheckDTO{
		DefinitionID: d.ID.String(), Key: d.Key, Plugin: checkPluginName(d.Plugin), Params: params,
		IntervalSeconds: int(d.Interval / time.Second), Enabled: d.Enabled, Origin: d.Origin,
		Source: string(d.BindingKind),
	}
	switch d.BindingKind {
	case checks.BindingGroup:
		if d.GroupID != nil {
			dto.SourceID = d.GroupID.String()
			dto.SourceName = groupNames[dto.SourceID]
		}
	case checks.BindingHost:
		if d.HostID != nil {
			dto.SourceID = d.HostID.String()
			dto.SourceName = hostName
		}
	case checks.BindingOrg:
		// Bound to the organization itself: no single group or host to name.
	}
	// A disabled check is not evaluated: rule loading gives each of its
	// tuples interval 0 and measures nothing against its items, so the
	// page calls none of its frozen rows vanished either.
	vanishedInterval := d.Interval
	if !d.Enabled {
		vanishedInterval = 0
	}
	dto.Values = toHostCheckValues(d.Key, d.Interval, vanishedInterval, heldAsEvaluated(d.Key, d.Enabled, values, states), now, states, ignored)
	return dto
}

// toLocalHostCheckDTO is a check defined in the host's agent.yaml (backlog
// 3.5a): read-only, so no definition id, source or origin but "local", and
// enabled — it runs whenever the agent does.
func toLocalHostCheckDTO(r checks.Resolved, values []askedValue, now time.Time, states map[rules.Tuple]rules.TupleState, ignored map[ignoredKey]items.Resolution) hostCheckDTO {
	params := r.Params
	if params == nil {
		params = map[string]any{}
	}
	return hostCheckDTO{
		Key: r.Key, Plugin: checkPluginName(r.Plugin), Params: params,
		IntervalSeconds: int(r.Interval / time.Second), Enabled: true,
		Origin: string(checks.BindingLocal), Source: string(checks.BindingLocal),
		Values: toHostCheckValues(r.Key, r.Interval, r.Interval, heldAsEvaluated(r.Key, true, values, states), now, states, ignored),
	}
}

// toHostCheckValues renders one check's current values: each with its
// staleness against the check's own interval, whether it vanished, the rule
// engine's verdict on its tuple and what an item decision says about it.
//
// values are the ones the check still asks for (stillAsked), the same set
// rule loading measures an item's newest reading over; like rule loading,
// ItemNewest counts only their error-free readings. vanishedInterval is
// the interval rule loading would measure a vanished row with: the check's
// own, or 0 for a disabled check, which nothing evaluates.
//
// A held value (askedValue.heldOn) is the evaluation's held tuple: neither
// stale, nor vanished, nor a stale verdict — its reading and state wait,
// unjudged, for its item to leave the state held_while names — and, like
// rule loading, its reading is no evidence of the item's newest.
func toHostCheckValues(key string, interval, vanishedInterval time.Duration, values []askedValue, now time.Time, states map[rules.Tuple]rules.TupleState, ignored map[ignoredKey]items.Resolution) []hostCheckValueDTO {
	newest := rules.ItemNewest{}
	for _, c := range values {
		if c.heldOn == "" {
			newest.Observe(rules.Tuple{CheckKey: key, Item: c.Item, Metric: c.Metric}, c.At, c.Err)
		}
	}
	out := make([]hostCheckValueDTO, len(values))
	for i, c := range values {
		v := hostCheckValueDTO{Item: c.Item, Metric: c.Metric, Value: c.Value, Error: c.Err, At: c.At}
		if c.Value != nil {
			if problem := checks.ValueProblem(*c.Value); problem != "" {
				// Stored before ingest refused it (backlog 3.11c): JSON has no
				// spelling for ±Inf or NaN, so it reads as the error instead.
				v.Value, v.Error = nil, problem
			}
		}
		if c.Label != nil {
			v.Label = *c.Label
		}
		// Staleness is measured against this check's own interval, so a
		// five-minute disk check is not called stale a minute after its
		// last reading while a ten-second CPU check is.
		v.Stale = now.Sub(c.At) > time.Duration(staleIntervals)*interval
		v.Vanished = newest.Vanished(rules.Tuple{CheckKey: key, Item: c.Item, Metric: c.Metric}, c.At, vanishedInterval)
		if st, ok := states[rules.Tuple{CheckKey: key, Item: c.Item, Metric: c.Metric}]; ok {
			state := string(st.State)
			since, evaluatedAt := st.Since, st.EvaluatedAt
			v.State, v.Since, v.Flapping = &state, &since, st.Flapping
			v.EvaluatedAt = &evaluatedAt
			// Same three-interval rule as Stale above, against the moment
			// the verdict was formed rather than the moment the reading
			// arrived: a stopped evaluator still has fresh samples flowing
			// in (Stale stays false) but stops advancing EvaluatedAt.
			v.StateStale = now.Sub(evaluatedAt) > time.Duration(staleIntervals)*interval
		}
		if c.heldOn != "" {
			v.HeldWhile, v.Stale, v.StateStale, v.Vanished = c.heldOn, false, false, false
		}
		// Every tuple, item-less ones included (backlog 3.45): the filter
		// that used to stand here was the second half of the same wrong
		// rule hostIgnoredItems carried, and leaving either in place
		// keeps the flag silent for a glob an operator really did write.
		if res, ok := ignored[ignoredKey{CheckKey: key, Item: c.Item}]; ok {
			v.Ignored = res.Ignored()
			if res.Decision != nil {
				decided := toItemDecisionDTO(*res.Decision)
				v.DecidedBy = &decided
			}
		}
		out[i] = v
	}
	return out
}

// ignoredKey identifies one (check_key, item) pair — an item decision's own
// unit of effect, since every metric of the same item shares its fate
// (items.Target carries no metric of its own, for the same reason).
type ignoredKey struct{ CheckKey, Item string }

// hostIgnoredItems resolves, for every (check_key, item) pair hostID's
// current values carry, what an item decision currently says about it —
// through items.Decide, the exact function the evaluation ticker runs,
// over the organization's own decisions plus this host's. This is the
// read side's only way to learn "ignored" at all: Apply deletes an ignored
// tuple's check_states row (its own doc comment says why), so there is no
// state to read it off of — see internal/items' own design note, "the read
// side therefore cannot learn 'ignored' from a state".
//
// It returns the whole items.Resolution, not just its verdict, because
// hostCheckValueDTO reports both: the verdict as `ignored` and the
// decision that produced it as `decided_by`. Keeping them one value from
// one Decide call is what makes it impossible for the two to disagree —
// see DecidedBy's own doc comment for the bug that cost.
//
// Every tuple is asked, including the itemless ones (backlog 3.45). This
// used to skip them, on the stated grounds that "metrics with no item
// (cpu, memory) have nothing to ignore" — which is not true of the code
// beside it: items.Match("*", "") is true, so a host-scoped glob over
// check_key cpu genuinely drops cpu.used_pct from judgement, and the
// evaluation path (internal/rules.resolveIgnored) runs Decide over the
// empty-item tuples for exactly that reason. The read side skipping them
// is what made an operator's own silencing invisible on the host page:
// the metric really did stop being judged, and the `ignored` badge could
// not say so.
func hostIgnoredItems(ctx context.Context, deps Deps, orgID, hostID uuid.UUID, current []checks.Current, resolved checks.ResolvedSet) (map[ignoredKey]items.Resolution, error) {
	// Decisions, not ListDecisions: this route is polled every 30 s per
	// open host page, and the only decisions that can ever govern an item
	// on this host are the organization's own plus this host's — exactly
	// what Decisions asks for, through the index the evaluation ticker's
	// own lookup uses. Decide's applies() would drop every other host's
	// anyway, so the result is identical and the read is narrower.
	ds, err := deps.Items.Decisions(ctx, orgID, &hostID)
	if err != nil {
		slog.ErrorContext(ctx, "host checks: item decisions", "org_id", orgID, "host_id", hostID, "err", err)
		return nil, huma.Error500InternalServerError("internal error")
	}
	// The plugin of a check is its resolved definition's; for a key the host
	// no longer resolves it is the owner of the metric of the key's newest
	// reading, which is what the evaluation uses (backlog 3.13g). Older
	// readings left by a plugin switched under the same key do not count.
	plugins := map[string]string{}
	for _, c := range resolved.All() {
		plugins[c.Key] = c.Plugin
	}
	owners := checkplugins.MetricOwners()
	newest := map[ignoredKey]time.Time{}
	fallback := map[ignoredKey]string{}
	for _, c := range current {
		k := ignoredKey{CheckKey: c.CheckKey, Item: c.Item}
		owner, ok := owners[c.Metric]
		if prev, seen := newest[k]; !ok || (seen && !c.At.After(prev)) {
			continue
		}
		newest[k], fallback[k] = c.At, owner
	}
	out := make(map[ignoredKey]items.Resolution, len(current))
	for _, c := range current {
		k := ignoredKey{CheckKey: c.CheckKey, Item: c.Item}
		if _, ok := out[k]; ok {
			continue
		}
		plugin, ok := plugins[c.CheckKey]
		if !ok {
			plugin = fallback[k]
		}
		out[k] = items.Decide(ds, items.Target{HostID: hostID, CheckKey: c.CheckKey, Plugin: plugin, Item: c.Item})
	}
	return out, nil
}

// currentTupleStates loads hostID's stored tuple states and keeps only the
// ones whose check currently resolves an interval — the read-side half of
// Task 8's own evaluator contract (states.go): a tuple whose check was
// deleted or disabled is excluded from evaluation from that point on, and
// its check_states row is deliberately left exactly as the evaluator last
// wrote it (states_store.go's own doc comment says why: it is not this
// package's write to make). Left unfiltered, a check that used to be crit
// and got disabled — or deleted outright — would show that stale verdict
// on the host page for ever, indistinguishable from a live one.
//
// resolvedKeys is resolvedKeysOf the caller's
// deps.Checks.ResolveHostWithLocal, the exact same input
// rules.ContextForHost feeds the evaluator (see internal/app/rules_ports.go's
// own adapter): a disabled definition, or a key nothing binds any more, is
// absent from it, so "present here" and "the evaluator would still
// evaluate this tuple" are the same question asked of the same data. A deleted check's tuple never reaches this
// filter at all — its key is not in the caller's own `effective` list
// either, so toHostCheckDTO never looks it up — this only ever matters for
// the disabled case, where the check still appears (Enabled: false) but
// must not carry a live-looking state.
//
// The caller maps ResolveHostWithLocal's failure as the checks.Service
// fault it is; StatesForHost's is mapped and logged here in its own name
// rather than folded into mapChecksErr's "unmapped checks error": it is
// rules.StateStore's, and logging it as a checks failure would send
// on-call triage at the wrong package for a fault this route did nothing
// to cause.
func currentTupleStates(ctx context.Context, deps Deps, orgID, hostID uuid.UUID, resolvedKeys map[string]bool) (map[rules.Tuple]rules.TupleState, error) {
	states, err := deps.RuleStates.StatesForHost(ctx, orgID, hostID)
	if err != nil {
		slog.ErrorContext(ctx, "host checks: rule states", "org_id", orgID, "host_id", hostID, "err", err)
		return nil, huma.Error500InternalServerError("internal error")
	}
	byTuple := make(map[rules.Tuple]rules.TupleState, len(states))
	for _, st := range states {
		if !resolvedKeys[st.Tuple.CheckKey] {
			continue
		}
		byTuple[st.Tuple] = st
	}
	return byTuple, nil
}

// resolvedKeysOf is the set of check keys the manager still resolves an
// interval for — the one question "does this tuple still exist?"
// reduces to on the read side, and the exact input rules.ContextForHost
// feeds the evaluator (internal/app/rules_ports.go's own adapter). A
// disabled definition, or a key nothing binds any more, is absent from
// ResolveHostWithLocal's set, so "present here" and "the evaluator would still
// evaluate this tuple" are the same question asked of the same data.
//
// Two routes read the same host and must agree about which of its tuples
// exist: this one (currentTupleStates, for the states on the host page) and
// the effective-rules view (toTuples in rule_handlers.go), which applies the
// same key set from the same resolved set plus the item filter. A tuple
// missing from one and listed by the other is two reads of one host
// contradicting each other. The route resolves once for its states and for
// the checks defined on the host.
func resolvedKeysOf(resolved checks.ResolvedSet) map[string]bool {
	// Synthetic and local checks included: their results are tuples like
	// any other (backlogs 3.13, 3.5a), and ContextForHost resolves them an
	// interval too.
	all := resolved.All()
	keys := make(map[string]bool, len(all))
	for _, c := range all {
		keys[c.Key] = true
	}
	return keys
}

// monitoringGroupNames maps group id to name, for naming the scope a
// group-bound check came from ("why does this check run on this host").
func monitoringGroupNames(ctx context.Context, deps Deps, orgID uuid.UUID) (map[string]string, error) {
	groups, err := deps.Checks.ListGroups(ctx, orgID)
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(groups))
	for _, g := range groups {
		names[g.ID.String()] = g.Name
	}
	return names, nil
}
