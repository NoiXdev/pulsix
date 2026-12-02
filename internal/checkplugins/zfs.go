package checkplugins

import "slices"

// zfsPlugin: ZFS pool health (backlog 3.9a). pools optionally limits the
// check to the listed pools; the whole-host item "" (the pool count,
// host-level errors) is reported whatever the list says. optional_pools
// (backlog 3.74) names pools that may be absent: one zpool list does not
// print reports only zfs.state EXPORTED, while a pool only in pools that
// is absent reports only zfs.state MISSING.
func zfsPlugin() Descriptor {
	return Descriptor{
		Name: "zfs",
		Runs: Agent,
		Params: []ParamSpec{
			hardwareList("pools", FormatNoControl),
			hardwareList("optional_pools", FormatNoControl),
		},
		ItemParam:           "pools",
		HostItemAlwaysAsked: true,
		ItemAsked:           zfsItemAsked,
		HeldWhile:           &HeldState{Metric: zfsState, Labels: []string{ZFSStateExported, ZFSStateMissing}},
		Metrics: []MetricSpec{
			{Name: "zfs.state", Kind: Discrete},
			{Name: "zfs.capacity_pct", Kind: Numeric, Aggregate: AggMax},
			{Name: "zfs.size_bytes", Kind: Numeric, Aggregate: AggNone},
			{Name: "zfs.free_bytes", Kind: Numeric},
			{Name: "zfs.fragmentation_pct", Kind: Numeric, Aggregate: AggMax},
			{Name: "zfs.errors_read", Kind: Numeric, Aggregate: AggMax},
			{Name: "zfs.errors_write", Kind: Numeric, Aggregate: AggMax},
			{Name: "zfs.errors_checksum", Kind: Numeric, Aggregate: AggMax},
			{Name: "zfs.data_errors", Kind: Numeric, Aggregate: AggMax},
			{Name: "zfs.devices_unhealthy", Kind: Numeric},
			{Name: "zfs.scan", Kind: Discrete},
			{Name: "zfs.scan_pct", Kind: Numeric},
			{Name: "zfs.scrub_age_days", Kind: Numeric},
			{Name: "zfs.pools", Kind: Numeric},
		},
	}
}

// zfsState is the per-pool metric that carries the pool's state.
const zfsState = "zfs.state"

// The labels the agent's zfs plugin reports as zfs.state for a named pool
// zpool list does not print. The agent's plugin
// (internal/agent/checks/plugins/zfs) reports these very constants, so
// HeldWhile cannot drift from what it reports.
const (
	// ZFSStateExported: absent, and named in optional_pools.
	ZFSStateExported = "EXPORTED"
	// ZFSStateMissing: absent, and named only in pools.
	ZFSStateMissing = "MISSING"
)

// zfsItemAsked: the agent reports the imported pools named in either list,
// or, while pools is empty, every imported pool besides the optional ones —
// optional_pools never narrows. entries is pools.
func zfsItemAsked(params map[string]any, entries []string, item string) bool {
	if len(entries) == 0 {
		return true
	}
	optional, _ := stringList(params["optional_pools"])
	return slices.Contains(entries, item) || slices.Contains(optional, item)
}
