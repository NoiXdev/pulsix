package tenancy

import "slices"

// grantableExtras is the allow-list of permissions a member can hold as an
// extra on top of their role (backlog 3.137, spec 2026-11-28 agent rollout
// link, goal 1). A later item makes another permission grantable by listing
// it here; there are no custom roles. A stored extra that is not on this
// list grants nothing, so removing an entry fails closed.
var grantableExtras = []Permission{PermDevicesApprove}

// GrantableExtras returns the allow-list in its canonical order.
func GrantableExtras() []Permission { return slices.Clone(grantableExtras) }

// Grantable reports whether p may be held as an extra permission.
func Grantable(p Permission) bool { return slices.Contains(grantableExtras, p) }

// AllowsWithExtras reports whether role, or one of extras, allows perm. An
// extra satisfies exactly the permission it names, and only while that
// permission is grantable: it never implies another permission, the way a
// role does.
func AllowsWithExtras(role Role, extras []Permission, perm Permission) bool {
	if Allows(role, perm) {
		return true
	}
	return Grantable(perm) && slices.Contains(extras, perm)
}
