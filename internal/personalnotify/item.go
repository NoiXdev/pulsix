// Package personalnotify delivers the personal notification matrix
// (backlog 4.44a, spec docs/superpowers/specs/2026-11-30-personal-
// notifications-design.md): a notifier that turns alert events and the
// other sources' notices into deliveries for the members whose role allows
// them and whose resolved cell is on, the in-app items behind the bell
// (1.12a) with their burst summaries, and their 30-day retention. The
// matrix itself is internal/notifyprefs.
package personalnotify

import (
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/notifyprefs"
)

// Subject is what an item names (plan R18): names only, never a value, a
// detail, a reason or output. The SPA renders the text from the event and
// these fields.
type Subject struct {
	// Host is the alert's host, or its cluster for a cluster alert.
	Host string `json:"host,omitempty"`
	// Check and Item are the alert's check key and item ("" for the host
	// roll-up).
	Check string `json:"check,omitempty"`
	Item  string `json:"item,omitempty"`
	// Severity is the alert's severity when it was announced.
	Severity string `json:"severity,omitempty"`
	// RequestKind is the run request's kind.
	RequestKind string `json:"request_kind,omitempty"`
	// Template is the run's or the request's template.
	Template string `json:"template,omitempty"`
	// Devices is how many devices started waiting.
	Devices int `json:"devices,omitempty"`
}

// Item is one entry of the bell's list. A summary stands for Count items,
// its newest children listed under it.
type Item struct {
	ID                   uuid.UUID
	Event                notifyprefs.Event
	Summary              bool
	Count                int
	Subject              Subject
	Link                 string
	CreatedAt, UpdatedAt time.Time
	Read                 bool
	Children             []Item
}

// Tuning of the in-app list (plan R12, R15).
const (
	// BurstWindow is how close items of one event must come to fold into
	// a summary.
	BurstWindow = time.Minute
	// BurstMin is how many unread items of one event within the window
	// make a summary.
	BurstMin = 3
	// MaxChildren is how many of a summary's items the list shows.
	MaxChildren = 20
	// Retention is how long an item is kept after its last activity.
	Retention = 30 * 24 * time.Hour
	// MaxList bounds one list read.
	MaxList = 100
	// Lookback is how far back the alert pass reads events by the time
	// they were written (plan R8).
	Lookback = 24 * time.Hour
)

// delivery is one item or mail for one person, as the fan-out decided;
// host is the alert's host whose monitoring groups decide (uuid.Nil: none).
type delivery struct {
	user    uuid.UUID
	host    uuid.UUID
	event   notifyprefs.Event
	subject Subject
	link    string
}
