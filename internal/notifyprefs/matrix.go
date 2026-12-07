// Package notifyprefs is the personal notification matrix (backlog 4.44a,
// spec docs/superpowers/specs/2026-11-30-personal-notifications-design.md):
// events down the side, delivery kinds across the top, and five layers of
// cells, the most specific of which that says something wins. It owns the
// model, the one resolver (Prefs.Effective) and the person's settings
// document; delivery lives in internal/personalnotify.
package notifyprefs

import (
	"slices"

	"github.com/noixdev/pulsix/internal/tenancy"
)

// Event is a row of the matrix.
type Event string

// The rows, in the order the settings page shows them.
const (
	EventRunRequestWaiting Event = "run_request_waiting"
	EventDeviceWaiting     Event = "device_waiting"
	EventAlertCritical     Event = "alert_critical"
	EventAlertWarning      Event = "alert_warning"
	EventAlertUnknown      Event = "alert_unknown"
	EventAlertResolved     Event = "alert_resolved"
	EventRunFailed         Event = "run_failed"
)

var events = []Event{
	EventRunRequestWaiting, EventDeviceWaiting, EventAlertCritical, EventAlertWarning,
	EventAlertUnknown, EventAlertResolved, EventRunFailed,
}

// Events lists every row in display order.
func Events() []Event { return slices.Clone(events) }

// Valid reports whether e is a row.
func (e Event) Valid() bool { return slices.Contains(events, e) }

// AlertRow reports whether e is about an alert: only those rows have a
// person×monitoring group layer.
func (e Event) AlertRow() bool {
	switch e {
	case EventAlertCritical, EventAlertWarning, EventAlertUnknown, EventAlertResolved:
		return true
	}
	return false
}

// Permission is what a member must hold to be offered and told about e
// (the spec's "Who can get it"); evaluated when sending and when reading.
func (e Event) Permission() tenancy.Permission {
	switch e {
	case EventRunRequestWaiting:
		return tenancy.PermJobsRun
	case EventDeviceWaiting:
		return tenancy.PermDevicesApprove
	case EventRunFailed:
		return tenancy.PermJobsRead
	}
	return tenancy.PermChecksRead
}

// Allowed reports whether a member with role and the extra permissions
// extras may get e. An extra counts only for a permission that can be
// held as one (devices.approve).
func Allowed(e Event, role tenancy.Role, extras []tenancy.Permission) bool {
	p := e.Permission()
	return tenancy.Allows(role, p) || (tenancy.Grantable(p) && slices.Contains(extras, p))
}

// Kind is a column of the matrix: a delivery kind.
type Kind string

// The columns: in app (4.44a), e-mail (4.44b) and browser push (4.44c;
// not available while PULSIX_PUSH=off).
const (
	KindInApp Kind = "in_app"
	KindEmail Kind = "email"
	KindPush  Kind = "push"
)

var kinds = []Kind{KindInApp, KindEmail, KindPush}

// Kinds lists every column in display order.
func Kinds() []Kind { return slices.Clone(kinds) }

// Valid reports whether k is a column.
func (k Kind) Valid() bool { return slices.Contains(kinds, k) }

// Layer is where a cell is stored, from the least to the most specific.
type Layer string

// The layers (spec "Layers").
const (
	LayerInstallation Layer = "installation"
	LayerOrg          Layer = "org"
	LayerUser         Layer = "user"
	LayerUserOrg      Layer = "user_org"
	LayerUserGroup    Layer = "user_group"
)

// Cell is one (event, kind) pair.
type Cell struct {
	Event Event
	Kind  Kind
}

// Default is the installation default of c when no installation row says
// otherwise (owner, 2026-11-30): in app and push on for run requests,
// devices and critical alerts; a failed run in app only (backlog 2.157,
// push stays off); everything else off; e-mail never on, so nobody gets
// mail without choosing it.
func Default(c Cell) bool {
	if c.Kind == KindEmail {
		return false
	}
	if c.Event == EventRunFailed {
		return c.Kind == KindInApp
	}
	switch c.Event {
	case EventRunRequestWaiting, EventDeviceWaiting, EventAlertCritical:
		return true
	}
	return false
}
