// Package maintenance holds maintenance windows (spec 2026-09-18 §6): a
// host, an inventory group or the whole organization is in maintenance
// either once (starts_at to ends_at) or on a recurring timetable (a cron
// expression in a time zone, each occurrence lasting a duration). v0.2d
// uses them for the schedules' maintenance guard and the calendar; v0.4
// adds monitoring-group targets and alert silencing.
package maintenance

import (
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Sentinels the API maps to HTTP.
var (
	ErrNotFound         = errors.New("not found")
	ErrInvalidInput     = errors.New("invalid input")
	ErrNameTaken        = errors.New("name already in use")
	ErrRevisionMismatch = errors.New("revision mismatch")
)

// TargetKind is what a window covers.
type TargetKind string

const (
	TargetHost            TargetKind = "host"
	TargetGroup           TargetKind = "inventory_group"
	TargetMonitoringGroup TargetKind = "monitoring_group"
	TargetOrg             TargetKind = "org"
	// TargetCluster covers a virtualization cluster (backlog 3.133a): its
	// alerts and its nodes' alerts. It guards no Ansible run
	// (HostsInMaintenance), like a monitoring group.
	TargetCluster TargetKind = "cluster"
)

// Reason is why a window exists: a plain maintenance window, or the face
// v0.4a gives alert silencing — a one-off window with internal visibility
// and Reason = ReasonSilence, reusing targets, overlap handling, RLS, API
// and GUI instead of standing up a parallel subsystem.
type Reason string

const (
	ReasonMaintenance Reason = "maintenance"
	ReasonSilence     Reason = "silence"
)

// Visibility says whether a window is announced on status pages (backlog
// 4.11, 5.7; plan 5A-3).
type Visibility string

const (
	// VisibilityInternal is every window's default: nobody outside the
	// organization hears of it (a status page still shows its components
	// as under maintenance, without saying why).
	VisibilityInternal Visibility = "internal"
	// VisibilityPublic announces the window, under its public title and
	// text, on the status pages it is linked to.
	VisibilityPublic Visibility = "public"
)

// PageRef is a status page a public window is announced on. Name is read
// with the window; a write needs only ID.
type PageRef struct {
	ID   uuid.UUID
	Name string
}

// Window is one stored maintenance window. A one-off window has StartsAt
// and EndsAt; a recurring one has Cron, Duration and Timezone.
type Window struct {
	ID, OrgID  uuid.UUID
	Name       string
	TargetKind TargetKind
	// TargetID is the host, inventory group or monitoring group; nil for
	// the organization.
	TargetID *uuid.UUID
	// TargetName is the host's or group's name, read with the window.
	TargetName           string
	StartsAt, EndsAt     *time.Time
	Cron                 string
	Duration             time.Duration
	Timezone             string
	Note                 string
	Reason               Reason
	CreatedBy            *uuid.UUID
	CreatedAt, UpdatedAt time.Time
	Revision             int64
	// Visibility, PublicTitle, PublicText and Pages are the public
	// announcement (plan 5A-3): an internal window has none of them. A
	// public window whose last page was deleted keeps its visibility with
	// no pages, and is then announced nowhere (R7).
	Visibility              Visibility
	PublicTitle, PublicText string
	Pages                   []PageRef
	// KeepPages is write-only: Update leaves the stored links as they are
	// and ignores Pages (an update without a visibility, plan 5A-3 R4).
	// The links are carried over inside the store's transaction, so a
	// page deleted meanwhile is neither re-inserted nor refused (R16).
	KeepPages bool
	// LinkedAt is when the window was linked to the page it was read for;
	// set by PublicWindowsForPage only.
	LinkedAt time.Time
}

// Recurring reports whether the window repeats on a timetable.
func (w Window) Recurring() bool { return w.Cron != "" }

// DurationText is Duration without trailing zero units ("1h30m", "2h").
func (w Window) DurationText() string {
	if w.Duration == 0 {
		return ""
	}
	s := w.Duration.String()
	s = strings.TrimSuffix(s, "0s")
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// Input is what an operator submits for create and update. Duration is a
// Go-style duration such as "2h" or "90m".
type Input struct {
	Name             string
	TargetKind       TargetKind
	TargetID         *uuid.UUID
	StartsAt, EndsAt *time.Time
	Cron             string
	Duration         string
	Timezone         string
	Note             string
	// Reason is empty for a plain maintenance window; normalize defaults
	// it to ReasonMaintenance.
	Reason Reason
	// Visibility empty: a create is internal, an update keeps the stored
	// visibility, title, text and pages (plan 5A-3 R4). Given, it replaces
	// all four.
	Visibility              Visibility
	PublicTitle, PublicText string
	PageIDs                 []uuid.UUID
}

// Announcement is one stretch of a public window as a status page shows
// it (plan 5A-3 R8): only the words written for the public and the times,
// never the window's name, note, target or id.
type Announcement struct {
	// WindowID is the announced window and Timetable what decides its
	// stretches (status page subscriptions, plan 5C-3 R10): a one-off
	// window's start and end, a recurring window's cron, duration and
	// zone, so a recurring window moving on to its next stretch is no
	// change of it.
	WindowID  uuid.UUID
	Timetable string
	// Recurring is set for a window on a timetable: its stretches are
	// not news one by one (plan 5C-3, fix round 1, I1).
	Recurring bool
	// LinkedAt is when the window was linked to the page.
	LinkedAt    time.Time
	Title, Text string
	Start, End  time.Time
	// Active is true when the stretch has started.
	Active bool
}

// Occurrence is one concrete stretch of a window, for the calendar.
type Occurrence struct {
	WindowID   uuid.UUID
	Name       string
	TargetKind TargetKind
	TargetID   *uuid.UUID
	TargetName string
	Reason     Reason
	Start, End time.Time
}
