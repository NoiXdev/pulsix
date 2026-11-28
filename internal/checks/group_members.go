package checks

import (
	"time"

	"github.com/google/uuid"
)

// MemberMode is a host's manual entry in a monitoring group (backlog 4.1).
type MemberMode string

const (
	// MemberAdded makes the host a member whether or not the selector
	// matches it.
	MemberAdded MemberMode = "added"
	// MemberExcluded keeps the host out even though the selector matches
	// it.
	MemberExcluded MemberMode = "excluded"
)

// GroupMember is one manual entry: a host added to or excluded from a
// group. A host has at most one entry per group.
type GroupMember struct {
	OrgID, GroupID, HostID uuid.UUID
	Mode                   MemberMode
	CreatedAt              time.Time
}
