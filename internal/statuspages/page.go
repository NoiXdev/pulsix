// Package statuspages holds an organization's public status pages (backlog
// 5.1, 5.3, 5.4; spec docs/superpowers/specs/2026-12-01-status-pages-
// design.md; plan docs/superpowers/plans/2026-12-01-status-pages-5A-1.md):
// pages, their section headings and components, the addresses pages are
// reached at, and the public state of a component (Evaluator), which the
// admin preview, the public renderer and the history roll-up share.
//
// The package knows hosts, monitoring groups, evaluated states and
// maintenance windows only through its store and the ports in state.go,
// wired in internal/app.
package statuspages

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

// Sentinel errors the transports map.
var (
	ErrNotFound     = errors.New("not found")
	ErrInvalidInput = errors.New("invalid input")
	// ErrSlugTaken is a slug some page of the installation already has,
	// in this organization or another (slugs are installation-wide).
	ErrSlugTaken = errors.New("the address is already taken")
	// ErrConflict is a reorder whose list does not name exactly the
	// page's current sections or components: someone changed the page.
	ErrConflict = errors.New("the page changed; reload it and try again")
)

// Limits (plan R4).
const (
	MaxPagesPerOrg       = 50
	MaxSectionsPerPage   = 20
	MaxComponentsPerPage = 100
)

// Page is a status page.
type Page struct {
	ID, OrgID   uuid.UUID
	Slug        string
	Name        string
	Description string
	Published   bool
	// Language is the page's default language, "en" or "de".
	Language string
	// Timezone is an IANA name; it sets the history's day boundaries.
	Timezone       string
	ComponentCount int
	// The theme (plan 5C-1): AccentColor is "" or #rrggbb, LogoHash the
	// logo's SHA-256 or "" without one.
	AccentColor string
	Labels      Labels
	Indexable   bool
	LogoHash    string
	// SubscriptionsEnabled and PrivacyURL are the visitor e-mail
	// subscriptions' switch and privacy link (plan 5C-3 R9), written by
	// internal/statussubs.
	SubscriptionsEnabled bool
	PrivacyURL           string
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

// Appearance is what a person sets on a page's look (plan 5C-1 R11).
type Appearance struct {
	AccentColor string
	Indexable   bool
	Labels      Labels
}

// PageInput is what a person sets on a page.
type PageInput struct {
	Slug, Name, Description string
	Language, Timezone      string
	Published               bool
}

// Section is a heading on a page.
type Section struct {
	ID, PageID uuid.UUID
	Title      string
	Position   int
}

// TargetKind is what a component shows.
type TargetKind string

const (
	TargetHost  TargetKind = "host"
	TargetGroup TargetKind = "group"
	TargetCheck TargetKind = "check"
)

// Target is a component's target: a host (HostID), a monitoring group
// (GroupID) or one check on one host (HostID, CheckKey and Item; an empty
// Item means every item of the check).
type Target struct {
	Kind     TargetKind
	HostID   uuid.UUID
	GroupID  uuid.UUID
	CheckKey string
	Item     string
}

// Component is one row of a page.
type Component struct {
	ID, OrgID, PageID uuid.UUID
	SectionID         *uuid.UUID
	DisplayName       string
	Description       string
	Position          int
	Target            Target
	// HostName and GroupName name the target for the admin GUI only.
	HostName, GroupName string
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// ComponentInput is what a person sets on a component.
type ComponentInput struct {
	SectionID   *uuid.UUID
	DisplayName string
	Description string
	Target      Target
}

// Placement is a component with the page (and section) it sits on: the
// host's and the group's Status pages card.
type Placement struct {
	Component
	PageName     string
	SectionTitle string
}
