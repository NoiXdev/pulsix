package selector

import (
	"fmt"
	"slices"
	"strings"
)

// Host fields (backlog 3.59). A key under the reserved prefix "host." names
// a column of the host itself instead of a tag; "host.kind" (3.57's server
// or client) is the only one. A tag's key is never read for it, so
// `kind = client` keeps meaning a tag named kind.
const (
	// HostFieldPrefix starts every host-field key. It is reserved: no tag
	// key may start with it (hosts.validateTags), so such a key in a
	// selector never means two things.
	HostFieldPrefix = "host."
	hostKindField   = "host.kind"
)

// hostKinds are the values the hosts.kind column admits (migration 00090's
// CHECK, hosts.KindServer and hosts.KindClient; this package cannot import
// hosts, so TestSelectorKindsMatchHostKinds in package hosts pins the two).
var hostKinds = []string{"server", "client"}

// hostField marks c as the host.kind field when its key names it, and —
// for a selector being written now (strict) — refuses what a stored one
// may still carry: another key under host., a kind the column does not
// admit, and host.kind exists, which every host satisfies.
//
// A stored selector (strict false) keeps the meaning it had before host
// fields existed for every key but host.kind: a tag key under host. stays
// a tag, so a group saved with one before this release still resolves.
// host.kind is the field there too, with any value: one the column does
// not admit simply matches no host (or, with !=, every host).
func hostField(c condition, pos int, strict bool) (condition, error) {
	fail := func(format string, args ...any) (condition, error) {
		return condition{}, fmt.Errorf("selector: %s at position %d", fmt.Sprintf(format, args...), pos)
	}
	if c.key == hostKindField {
		c.field = true
		if !strict {
			return c, nil
		}
		if c.op == opExists {
			return fail("host.kind exists is always true: name a kind, e.g. host.kind = client")
		}
		for _, v := range c.values {
			if !slices.Contains(hostKinds, v) {
				return fail("host.kind must be %s, got %q", strings.Join(hostKinds, " or "), v)
			}
		}
		return c, nil
	}
	if strict && strings.HasPrefix(c.key, HostFieldPrefix) {
		return fail("unknown host field %q: only host.kind is supported (keys starting with %q are reserved for host fields)",
			c.key, HostFieldPrefix)
	}
	return c, nil
}

// fieldSQL is (condition).sql for the host.kind field: a comparison on the
// hosts alias h every caller of Selector.SQL already joins.
func (c condition) fieldSQL(offset int) (string, []any) {
	switch c.op {
	case opEq:
		return fmt.Sprintf("h.kind = $%d", offset+1), []any{c.values[0]}
	case opNeq:
		return fmt.Sprintf("h.kind <> $%d", offset+1), []any{c.values[0]}
	case opIn:
		placeholders := make([]string, len(c.values))
		args := make([]any, len(c.values))
		for i, v := range c.values {
			placeholders[i] = fmt.Sprintf("$%d", offset+1+i)
			args[i] = v
		}
		return "h.kind IN (" + strings.Join(placeholders, ", ") + ")", args
	case opExists:
		return "TRUE", nil
	default:
		return "", nil
	}
}
