package probes

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
)

// Assignment is one slot an agent probes: the agent's host probes the
// target host's check (CheckKey, Plugin, Params minus the vantage params)
// every Interval, against Address.
type Assignment struct {
	OrgID, AgentHostID, TargetHostID uuid.UUID
	CheckKey, Plugin                 string
	Params                           map[string]any
	Interval                         time.Duration
	Address                          string
}

// VantageRow is one current value of one vantage of a check: the shape of
// checks.Current plus the vantage ("manager" or the agent's host id).
type VantageRow struct {
	Vantage, Item, Metric string
	At                    time.Time
	Value                 *float64
	Label                 *string
	Err                   string
}

// SQLStore keeps probe assignments and per-vantage results (migration
// 00098). Every statement runs inside the organization the caller names
// (db.DB.WithOrg), so the row-level security of the tables applies.
type SQLStore struct {
	d   *db.DB
	q   *gen.Queries
	now func() time.Time
}

// StoreOption configures a SQLStore.
type StoreOption func(*SQLStore)

// WithStoreClock sets the clock RecordVantage judges a stored reading's
// time against (time.Now by default, the clock the stream's and the
// runner's timestamp checks use in production); tests step it.
func WithStoreClock(now func() time.Time) StoreOption {
	return func(s *SQLStore) { s.now = now }
}

// NewSQLStore builds the store on d.
func NewSQLStore(d *db.DB, opts ...StoreOption) *SQLStore {
	s := &SQLStore{d: d, q: gen.New(d), now: time.Now}
	for _, o := range opts {
		o(s)
	}
	return s
}

type slotKey struct {
	agent, target uuid.UUID
	key           string
}

func (a Assignment) slot() slotKey { return slotKey{a.AgentHostID, a.TargetHostID, a.CheckKey} }

func encodeParams(m map[string]any) ([]byte, error) {
	if m == nil {
		return []byte("{}"), nil
	}
	return json.Marshal(m)
}

func decodeParams(b []byte) (map[string]any, error) {
	m := map[string]any{}
	if len(b) > 0 {
		if err := json.Unmarshal(b, &m); err != nil {
			return nil, err
		}
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}

func toAssignment(r gen.ProbeAssignment) (Assignment, error) {
	params, err := decodeParams(r.Params)
	if err != nil {
		return Assignment{}, fmt.Errorf("decode params of %s/%s: %w", r.TargetHostID, r.CheckKey, err)
	}
	return Assignment{
		OrgID: r.OrgID, AgentHostID: r.AgentHostID, TargetHostID: r.TargetHostID, CheckKey: r.CheckKey,
		Plugin: r.Plugin, Params: params, Interval: time.Duration(r.IntervalSeconds) * time.Second, Address: r.Address,
	}, nil
}

// sameAssignment compares what an update would change: the identifying key
// is equal by construction.
// Params are compared as canonical JSON (encoding/json sorts map keys), so
// typed values (int, []string) equal what the column decodes to.
func sameAssignment(a, b Assignment) bool {
	if a.Plugin != b.Plugin || a.Interval != b.Interval || a.Address != b.Address {
		return false
	}
	pa, errA := encodeParams(a.Params)
	pb, errB := encodeParams(b.Params)
	return errA == nil && errB == nil && bytes.Equal(pa, pb)
}

// ReplaceOrgAssignments makes want the organization's complete set of
// assignments in one transaction: new ones are inserted, changed ones
// updated (unchanged rows are not written), and stored ones that are not in
// want deleted. Other organizations are never touched; every element of
// want must carry org, and no slot may appear twice.
//
// It expects a single writer per organization (the probe runner holding
// advisory lock 8314); it takes no lock of its own.
func (s *SQLStore) ReplaceOrgAssignments(ctx context.Context, org uuid.UUID, want []Assignment) error {
	return s.d.WithOrg(ctx, org, func(tx pgx.Tx) error {
		q := gen.New(tx)
		rows, err := q.ListProbeAssignmentsForOrg(ctx, org)
		if err != nil {
			return fmt.Errorf("list probe assignments: %w", err)
		}
		have := make(map[slotKey]Assignment, len(rows))
		for _, r := range rows {
			a, err := toAssignment(r)
			if err != nil {
				return err
			}
			have[a.slot()] = a
		}
		seen := make(map[slotKey]bool, len(want))
		for _, a := range want {
			if a.OrgID != org {
				return fmt.Errorf("assignment %s/%s names organization %s, not %s", a.TargetHostID, a.CheckKey, a.OrgID, org)
			}
			if seen[a.slot()] {
				return fmt.Errorf("duplicate assignment of %s/%s to agent %s", a.TargetHostID, a.CheckKey, a.AgentHostID)
			}
			seen[a.slot()] = true
			params, err := encodeParams(a.Params)
			if err != nil {
				return fmt.Errorf("encode params of %s/%s: %w", a.TargetHostID, a.CheckKey, err)
			}
			secs := int32(a.Interval / time.Second) //nolint:gosec // a check interval is bounded far below int32
			old, exists := have[a.slot()]
			switch {
			case !exists:
				err = q.InsertProbeAssignment(ctx, gen.InsertProbeAssignmentParams{
					OrgID: org, AgentHostID: a.AgentHostID, TargetHostID: a.TargetHostID, CheckKey: a.CheckKey,
					Plugin: a.Plugin, Params: params, IntervalSeconds: secs, Address: a.Address,
				})
			case !sameAssignment(old, a):
				err = q.UpdateProbeAssignment(ctx, gen.UpdateProbeAssignmentParams{
					OrgID: org, AgentHostID: a.AgentHostID, TargetHostID: a.TargetHostID, CheckKey: a.CheckKey,
					Plugin: a.Plugin, Params: params, IntervalSeconds: secs, Address: a.Address,
				})
			}
			if err != nil {
				return fmt.Errorf("write probe assignment %s/%s: %w", a.TargetHostID, a.CheckKey, err)
			}
		}
		for k := range have {
			if seen[k] {
				continue
			}
			if err := q.DeleteProbeAssignment(ctx, gen.DeleteProbeAssignmentParams{
				OrgID: org, AgentHostID: k.agent, TargetHostID: k.target, CheckKey: k.key,
			}); err != nil {
				return fmt.Errorf("delete probe assignment %s/%s: %w", k.target, k.key, err)
			}
		}
		return nil
	})
}

// AgentAssignments is what one agent probes, ordered by target and key.
func (s *SQLStore) AgentAssignments(ctx context.Context, org, agentHost uuid.UUID) ([]Assignment, error) {
	rows, err := s.q.ListProbeAssignmentsForAgent(ctx, gen.ListProbeAssignmentsForAgentParams{OrgID: org, AgentHostID: agentHost})
	if err != nil {
		return nil, fmt.Errorf("list agent probe assignments: %w", err)
	}
	out := make([]Assignment, len(rows))
	for i, r := range rows {
		if out[i], err = toAssignment(r); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// HostSlotAgents are the agent hosts currently assigned to each of keys'
// slots on host (the expected agent vantages of those checks), by check
// key, each ordered by agent host id; a key without agents has no entry.
// One read for all keys (backlog 3.79).
func (s *SQLStore) HostSlotAgents(ctx context.Context, org, host uuid.UUID, keys []string) (map[string][]uuid.UUID, error) {
	out := map[string][]uuid.UUID{}
	if len(keys) == 0 {
		return out, nil
	}
	rows, err := s.q.ListHostProbeSlotAgents(ctx, gen.ListHostProbeSlotAgentsParams{OrgID: org, TargetHostID: host, CheckKeys: keys})
	if err != nil {
		return nil, fmt.Errorf("list slot agents: %w", err)
	}
	for _, r := range rows {
		out[r.CheckKey] = append(out[r.CheckKey], r.AgentHostID)
	}
	return out, nil
}

// RecordVantage stores obs as the results of one vantage in one
// transaction: every observation upserts its probe_current row — unless
// the stored reading is newer and not in the future of the store's clock
// (UpsertProbeCurrent) — and a
// non-error one also adds a probe_samples row — an error is a current
// value only, like check_current. obs are validated by the caller; the
// target host of each is obs.HostID. A vantage other than "manager" or a
// canonical host id is refused by the table's CHECK. A target host that
// no longer exists fails the host foreign key and is ErrTargetGone, the
// whole call rolled back.
func (s *SQLStore) RecordVantage(ctx context.Context, org uuid.UUID, vantage string, obs []checks.Observation) error {
	if len(obs) == 0 {
		return nil
	}
	now := s.now()
	err := s.d.WithOrg(ctx, org, func(tx pgx.Tx) error {
		q := gen.New(tx)
		for _, o := range obs {
			var errText *string
			if o.Err != "" {
				e := o.Err
				errText = &e
			}
			if err := q.UpsertProbeCurrent(ctx, gen.UpsertProbeCurrentParams{
				OrgID: org, HostID: o.HostID, CheckKey: o.CheckKey, Vantage: vantage, Item: o.Item, Metric: o.Metric,
				Value: o.Value, Label: o.Label, At: o.At, Error: errText, Now: now,
			}); err != nil {
				return fmt.Errorf("upsert probe current: %w", err)
			}
			if o.Err != "" {
				continue
			}
			if err := q.InsertProbeSample(ctx, gen.InsertProbeSampleParams{
				At: o.At, OrgID: org, HostID: o.HostID, CheckKey: o.CheckKey, Vantage: vantage, Item: o.Item,
				Metric: o.Metric, Value: o.Value, Label: o.Label,
			}); err != nil {
				return fmt.Errorf("insert probe sample: %w", err)
			}
		}
		return nil
	})
	if db.IsForeignKeyViolation(err) {
		return fmt.Errorf("%w: %w", ErrTargetGone, err)
	}
	return err
}

// VantageCurrent is every vantage's current rows of one check on one host,
// ordered by vantage, item and metric.
func (s *SQLStore) VantageCurrent(ctx context.Context, org, host uuid.UUID, key string) ([]VantageRow, error) {
	rows, err := s.q.ListProbeCurrent(ctx, gen.ListProbeCurrentParams{OrgID: org, HostID: host, CheckKey: key})
	if err != nil {
		return nil, fmt.Errorf("list probe current: %w", err)
	}
	out := make([]VantageRow, len(rows))
	for i, r := range rows {
		out[i] = vantageRowOf(r)
	}
	return out, nil
}

// HostVantageCurrent is VantageCurrent for each of keys on host in one
// read (backlog 3.79), by check key; a key without rows has no entry.
func (s *SQLStore) HostVantageCurrent(ctx context.Context, org, host uuid.UUID, keys []string) (map[string][]VantageRow, error) {
	out := map[string][]VantageRow{}
	if len(keys) == 0 {
		return out, nil
	}
	rows, err := s.q.ListHostProbeCurrent(ctx, gen.ListHostProbeCurrentParams{OrgID: org, HostID: host, CheckKeys: keys})
	if err != nil {
		return nil, fmt.Errorf("list probe current: %w", err)
	}
	for _, r := range rows {
		out[r.CheckKey] = append(out[r.CheckKey], vantageRowOf(r))
	}
	return out, nil
}

func vantageRowOf(r gen.ProbeCurrent) VantageRow {
	row := VantageRow{Vantage: r.Vantage, Item: r.Item, Metric: r.Metric, At: r.At, Value: r.Value, Label: r.Label}
	if r.Error != nil {
		row.Err = *r.Error
	}
	return row
}

// DeleteVantages removes the current rows of every vantage of the slot
// that is not in keep (an empty keep removes them all). Samples stay until
// retention.
func (s *SQLStore) DeleteVantages(ctx context.Context, org, host uuid.UUID, key string, keep []string) error {
	if keep == nil {
		keep = []string{}
	}
	if err := s.q.DeleteProbeCurrentExcept(ctx, gen.DeleteProbeCurrentExceptParams{OrgID: org, HostID: host, CheckKey: key, Keep: keep}); err != nil {
		return fmt.Errorf("delete probe vantages: %w", err)
	}
	return nil
}

// VantageSeries downsamples one vantage's probe_samples of (key, item,
// metric) in [from, to) into at most buckets points, like the check's own
// series (checks.SQLStore.SeriesForHost).
func (s *SQLStore) VantageSeries(ctx context.Context, org, host uuid.UUID, key, vantage, item, metric string, from, to time.Time, buckets int) ([]checks.Point, error) {
	rows, err := s.q.ProbeSeriesForHost(ctx, gen.ProbeSeriesForHostParams{
		BucketSeconds: to.Sub(from).Seconds() / float64(buckets), OrgID: org, HostID: host,
		CheckKey: key, Vantage: vantage, Item: item, Metric: metric, FromAt: from, ToAt: to,
	})
	if err != nil {
		return nil, fmt.Errorf("vantage series: %w", err)
	}
	points := make([]checks.Point, len(rows))
	for i, r := range rows {
		points[i] = checks.Point{At: r.Bucket, Value: r.Value}
	}
	return points, nil
}
