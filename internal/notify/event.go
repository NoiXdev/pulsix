package notify

import (
	"time"

	"github.com/google/uuid"
)

// Category is what a schedule rule listens for (spec §7): failure,
// change (at least one host reported changed), success, skipped
// (skipped_* and missed decisions).
type Category string

const (
	CategoryFailure Category = "failure"
	CategoryChange  Category = "change"
	CategorySuccess Category = "success"
	CategorySkipped Category = "skipped"
)

// Categories lists every category in its canonical order.
func Categories() []Category {
	return []Category{CategoryFailure, CategoryChange, CategorySuccess, CategorySkipped}
}

// RunCategories lists the categories a webhook trigger's or a job
// template's rules take (backlog 2.72): a run's outcome. skipped is a
// schedule decision's and has no meaning there.
func RunCategories() []Category {
	return []Category{CategoryFailure, CategoryChange, CategorySuccess}
}

// ParseCategory accepts exactly the four category names.
func ParseCategory(s string) (Category, bool) {
	for _, c := range Categories() {
		if string(c) == s {
			return c, true
		}
	}
	return "", false
}

// EventKind names what a message is about.
type EventKind string

const (
	EventRunFinished     EventKind = "run.finished"
	EventScheduleSkipped EventKind = "schedule.skipped"
	EventScheduleFailed  EventKind = "schedule.failed"
	EventDigest          EventKind = "digest.weekly"
	EventTest            EventKind = "test"
	EventAlertBatch      EventKind = "alert.batch"
	// EventRunRequestWaiting announces a run request that waits for a
	// person's approval, EventRunRequestClosed its end once it was
	// announced: approved, rejected or expired (backlog 2.117).
	EventRunRequestWaiting EventKind = "run_request.waiting"
	EventRunRequestClosed  EventKind = "run_request.closed"
	// EventDevicesWaiting announces devices a rollout link enrolled that
	// wait for approval, EventDevicesCleared that none waits any more once
	// they were announced (backlog 3.137b).
	EventDevicesWaiting EventKind = "devices.waiting"
	EventDevicesCleared EventKind = "devices.cleared"
)

// Event is the fixed structure every message is rendered from — the
// default webhook body is its JSON form, a body template reads its
// fields. It deliberately has no field for log output, variables or
// secrets. Nil sections are absent for the kind.
type Event struct {
	Kind       EventKind  `json:"kind"`
	At         time.Time  `json:"at"`
	Org        OrgRef     `json:"org"`
	Categories []Category `json:"categories,omitempty"`
	Schedule   *NamedRef  `json:"schedule,omitempty"`
	// Trigger is the webhook trigger that started a run (or its chain's
	// root run) whose message its rules sent (backlog 2.72).
	Trigger  *NamedRef `json:"trigger,omitempty"`
	Template *NamedRef `json:"template,omitempty"`
	// FollowUpOf is set on the events of a chained run: Template is then the
	// follow-up template and FollowUpOf the template of the run that started
	// it. Schedule is the chain's root schedule.
	FollowUpOf *NamedRef        `json:"follow_up_of,omitempty"`
	Run        *RunSummary      `json:"run,omitempty"`
	Decision   *DecisionSummary `json:"decision,omitempty"`
	Digest     *DigestSummary   `json:"digest,omitempty"`
	Alerts     *AlertBatch      `json:"alerts,omitempty"`
	Request    *RequestSummary  `json:"request,omitempty"`
	Devices    *DevicesSummary  `json:"devices,omitempty"`
	URL        string           `json:"url,omitempty"`
}

// RequestSummary is a run request as its notifications name it (backlog
// 2.117): what it asks for, who asked, how many hosts a run reaches, when
// it expires and who decided it. Never its reason (free text an assistant
// wrote), its extra vars or overrides, or a secret; the link (Event.URL)
// leads to the page that shows the rest.
type RequestSummary struct {
	ID uuid.UUID `json:"id"`
	// Kind is the request's kind: run, retry_failed, schedule, trigger,
	// schedule_review or trigger_review.
	Kind string `json:"kind"`
	// Status is pending on the announcement and approved, rejected or
	// expired on the follow-up.
	Status string `json:"status"`
	// RequestedBy is the assistant token's name when ViaToken, else the
	// person's display name.
	RequestedBy string `json:"requested_by"`
	ViaToken    bool   `json:"via_token"`
	// Hosts is the number of hosts a run or retry targets; nil for the
	// other kinds and when the run picture could not be resolved.
	Hosts     *int      `json:"hosts,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
	// DecidedBy is the deciding person's display name on an approval or
	// rejection; empty otherwise.
	DecidedBy string `json:"decided_by,omitempty"`
}

// DevicesSummary is how many devices wait for approval (backlog 3.137b):
// all of them, and those not counted in an earlier message. Never a
// device's or a person's name; the link (Event.URL) leads to the list.
type DevicesSummary struct {
	Waiting int `json:"waiting"`
	New     int `json:"new"`
}

// OrgRef names the organization a message is about.
type OrgRef struct {
	ID   uuid.UUID `json:"id"`
	Slug string    `json:"slug"`
	Name string    `json:"name"`
}

// NamedRef is a schedule or template by id and name.
type NamedRef struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

// RunSummary is a finished run group: its result (succeeded, failed,
// cancelled), host counts from the stored per-host results, and timing.
type RunSummary struct {
	ID     uuid.UUID `json:"id"`
	Result string    `json:"result"`
	// Trigger says how the run, or its chain's root run, was started and
	// so whose rules sent the message (backlog 2.72): schedule, webhook or
	// manual.
	Trigger      string `json:"trigger,omitempty"`
	Hosts        int    `json:"hosts"`
	HostsOK      int    `json:"hosts_ok"`
	HostsChanged int    `json:"hosts_changed"`
	HostsFailed  int    `json:"hosts_failed"`
	// HostsNoResult counts targeted hosts the run reached no per-host
	// verdict on, because the job covering them ended without a recap
	// (backlog 2.81). They are excluded from HostsOK rather than counted
	// as fine, so hosts_ok + hosts_failed + hosts_no_result == hosts.
	HostsNoResult int `json:"hosts_no_result"`
	// HostsExcluded counts hosts the run never targeted because a
	// maintenance window excluded them. They are NOT part of Hosts, so
	// without this the message described only what remained — "9 hosts
	// (ok 9, changed 0, failed 0)" with no sign that three more were
	// left out (backlog 2.81).
	HostsExcluded   int        `json:"hosts_excluded"`
	StartedAt       *time.Time `json:"started_at,omitempty"`
	FinishedAt      *time.Time `json:"finished_at,omitempty"`
	DurationSeconds int64      `json:"duration_seconds"`
}

// DecisionSummary is a schedule occurrence that did not start a run.
type DecisionSummary struct {
	Outcome string    `json:"outcome"`
	Reason  string    `json:"reason,omitempty"`
	DueAt   time.Time `json:"due_at"`
}

// DigestSummary is the weekly digest's content (spec §7). Schedules
// holds at most MaxDigestSchedules entries (schedules.Service builds
// it): when the organization has more, Truncated is true and
// ScheduleCountTotal the true count — the renderers say "+N schedules
// without activity" for the difference, so a very large organization's
// digest still renders under maxBodyBytes instead of failing for ever.
type DigestSummary struct {
	From      time.Time        `json:"from"`
	To        time.Time        `json:"to"`
	Timezone  string           `json:"timezone"`
	Schedules []DigestSchedule `json:"schedules"`
	Slowest   []DigestRun      `json:"slowest"`

	Truncated          bool `json:"truncated,omitempty"`
	ScheduleCountTotal int  `json:"schedule_count_total,omitempty"`
}

// DigestSchedule is one schedule's week.
type DigestSchedule struct {
	ID       uuid.UUID `json:"id"`
	Name     string    `json:"name"`
	Runs     int       `json:"runs"`
	Failures int       `json:"failures"`
	Skipped  int       `json:"skipped"`
}

// DigestRun is one of the week's slowest runs. RunID is the run's first
// job (the run view); the outbox turns it into URL.
type DigestRun struct {
	Schedule        string    `json:"schedule"`
	RunID           uuid.UUID `json:"run_id"`
	StartedAt       time.Time `json:"started_at"`
	DurationSeconds int64     `json:"duration_seconds"`
	URL             string    `json:"url"`
}

// AlertBatch is one tick's alerts for one channel (spec v0.4b, decision 5:
// events are coalesced per channel, so one message lists what happened
// rather than one message per event). Count is the number of items before
// any truncation, so a reader can tell a complete list from a capped one.
type AlertBatch struct {
	Count int         `json:"count"`
	Items []AlertItem `json:"items"`
}

// AlertItem is one alert event in a batch. It names what happened and
// where, and nothing else: no log output, no variables, no secrets, the
// same promise the rest of this package makes.
type AlertItem struct {
	AlertID uuid.UUID `json:"alert_id"`
	// HostID is the all-zero id on a cluster alert, which has no host
	// (backlog 3.133a); HostName then carries the cluster's name and
	// ClusterID names the cluster.
	HostID   uuid.UUID `json:"host_id"`
	HostName string    `json:"host_name"`
	// ClusterID is set on an alert about a virtualization cluster: a
	// cluster alert, or a node's member alert (backlog 3.133a).
	ClusterID *uuid.UUID `json:"cluster_id,omitempty"`
	CheckKey  string     `json:"check_key"`
	Item      string     `json:"item,omitempty"`
	Metric    string     `json:"metric,omitempty"`
	// Vantage is set on an alert a per-vantage rule raised (backlog 3.77):
	// "manager" for the Pulsix server's own probe, or the probing agent's
	// host id. VantageName is that agent's host name, read when the
	// message is built; empty for the manager.
	Vantage     string    `json:"vantage,omitempty"`
	VantageName string    `json:"vantage_name,omitempty"`
	Severity    string    `json:"severity"`
	Event       string    `json:"event"`
	At          time.Time `json:"at"`
	URL         string    `json:"url,omitempty"`
	// NotSeenSince is set on a client's open absent warning alone (backlog
	// 3.57: the host-scope alert at severity warn): its agent's last
	// contact, read when the message is built. Absent on every other item.
	NotSeenSince *time.Time `json:"not_seen_since,omitempty"`
	// Detail is why the alert fired, as of the event the item is about
	// (backlog 3.13b): a synthetic check's failure reason, or a failed web
	// assertion and the value it saw. An escalation takes the alert's
	// latest. Absent when there is none. Part of it can come from the
	// monitored site, so the text renderings defuse it (agentText).
	Detail string `json:"detail,omitempty"`
}

// title names what a run message is about in its title: the schedule,
// else the webhook trigger, else the template (a run started by hand,
// backlog 2.72).
func (ev Event) title() string {
	for _, r := range []*NamedRef{ev.Schedule, ev.Trigger, ev.Template} {
		if r != nil && r.Name != "" {
			return r.Name
		}
	}
	return ""
}

// runCategories maps a finished run group to the categories it belongs
// to: its result (a cancelled run counts as a failure — it did not do its
// job) and change when any host reported changed.
func runCategories(result string, hostsChanged int) []Category {
	out := []Category{CategorySuccess}
	if result != "succeeded" {
		out = []Category{CategoryFailure}
	}
	if hostsChanged > 0 {
		out = append(out, CategoryChange)
	}
	return out
}

// decisionCategory maps a schedule decision that started no run to its
// category and event kind; ok is false for triggered (the run itself is
// reported when its group finishes).
func decisionCategory(outcome string) (Category, EventKind, bool) {
	switch outcome {
	case "skipped_overlap", "skipped_maintenance", "missed":
		return CategorySkipped, EventScheduleSkipped, true
	case "failed":
		return CategoryFailure, EventScheduleFailed, true
	}
	return "", "", false
}
