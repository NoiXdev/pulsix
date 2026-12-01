// Package incidents holds what an organization tells the public about
// something that broke (backlog 5.6; spec docs/superpowers/specs/2026-12-01-
// status-pages-design.md, "5B: incidents"; plan docs/superpowers/plans/
// 2026-12-01-status-pages-5B-incidents.md): an incident with a public
// title, a stated impact and timestamped Markdown updates, published on
// status pages and naming the components it affects.
//
// The incident's status is always its newest update's (plan R3). The
// package knows status pages only through its store's tables and the
// monitoring groups through the Membership port; internal/app adapts its
// public read (Service.PageIncidents) to internal/statuspages.
package incidents

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

// Sentinel errors the transports map.
var (
	ErrNotFound     = errors.New("not found")
	ErrInvalidInput = errors.New("invalid input")
)

// Limits (plan R5, R12, R16).
const (
	MaxTitleLen      = 100
	MaxBodyLen       = 5000
	MaxPages         = 50
	MaxComponents    = 100
	MaxUpdates       = 50
	MaxListed        = 200
	PastIncidentDays = 14
	// A public page lists at most MaxShownOpen open and MaxShownPast
	// resolved incidents, and its bars' tooltips name the newest
	// MaxTimelineIncidents incidents of the shown history (fix round 1,
	// finding 2).
	MaxShownOpen         = 20
	MaxShownPast         = 10
	MaxTimelineIncidents = 100
	// MaxShownUpdates is how many of a listed incident's newest updates a
	// public page shows (controller ruling R29, fix round 2); the admin
	// page shows all.
	MaxShownUpdates = 10
)

// Status is where an incident stands, as its newest update says.
type Status string

const (
	StatusInvestigating Status = "investigating"
	StatusIdentified    Status = "identified"
	StatusMonitoring    Status = "monitoring"
	StatusResolved      Status = "resolved"
)

// Impact is what the author states the incident does; it is not measured.
type Impact string

const (
	ImpactDegraded Impact = "degraded"
	ImpactOutage   Impact = "outage"
)

// Incident is one incident with its links; Updates are set by Get only,
// oldest first.
type Incident struct {
	ID, OrgID  uuid.UUID
	Title      string
	Status     Status
	Impact     Impact
	AlertID    *uuid.UUID
	CreatedBy  *uuid.UUID
	CreatedAt  time.Time
	UpdatedAt  time.Time
	ResolvedAt *time.Time
	Pages      []PageRef
	Components []ComponentRef
	Updates    []Update
	// EarlierUpdates counts the updates a public page read left out
	// (PageQuery.MaxUpdates); zero everywhere else.
	EarlierUpdates int
}

// PageRef names a page an incident is published on.
type PageRef struct {
	ID   uuid.UUID
	Name string
}

// ComponentRef names a component an incident affects and the page it is
// on.
type ComponentRef struct {
	ID, PageID uuid.UUID
	Name       string
}

// Update is one timestamped statement.
type Update struct {
	ID, IncidentID uuid.UUID
	Status         Status
	Body           string
	CreatedAt      time.Time
	CreatedBy      *uuid.UUID
	EditedAt       *time.Time
	EditedBy       *uuid.UUID
}

// Input creates an incident with its first update.
type Input struct {
	Title        string
	Impact       Impact
	Status       Status
	Body         string
	PageIDs      []uuid.UUID
	ComponentIDs []uuid.UUID
	AlertID      *uuid.UUID
}

// Settings are what an incident's edit changes: never its status, which
// only updates move.
type Settings struct {
	Title        string
	Impact       Impact
	PageIDs      []uuid.UUID
	ComponentIDs []uuid.UUID
}

// Filter narrows the admin list. Status is "", "open" or a Status.
type Filter struct {
	PageID *uuid.UUID
	Status string
}

// Suggestion is the prefill of an incident started from a host, a group
// or an alert (plan R8): page and component ids, in page order.
type Suggestion struct {
	PageIDs      []uuid.UUID
	ComponentIDs []uuid.UUID
}

// PageQuery bounds a public page's read (fix round 1, finding 2).
type PageQuery struct {
	// PastSince is the earliest resolution a past incident may have;
	// TimelineSince the start of the shown history.
	PastSince, TimelineSince time.Time
	MaxOpen, MaxPast         int
	MaxTimeline              int
	// MaxUpdates is how many of each shown incident's newest updates
	// are read.
	MaxUpdates int
}

// PageRead is what a public page knows about incidents. Shown are the
// open incidents it lists (newest first) and then the past ones (last
// resolved first), with the page's components and every update, bodies
// included; OpenImpacts and Affected cover every open incident on the
// page, for the banner and the markers; Timeline holds the newest
// incidents affecting the page's components in the history, with their
// page components and the updates' status and time only (no body).
type PageRead struct {
	Shown       []Incident
	OpenImpacts []Impact
	Affected    []uuid.UUID
	Timeline    []Incident
}
