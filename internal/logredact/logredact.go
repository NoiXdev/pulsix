// Package logredact keeps bearer secrets that ride in request paths out
// of logs: an old-style invitation link's token (backlog 7.80) and a
// rollout link's token and pairing codes (backlog 3.137b). The request
// log (internal/api) and the rollout routes' own error logs
// (internal/rolloutweb) share it.
package logredact

import (
	"net/url"
	"path"
	"strings"
)

// InviteURI is what the request log shows for the SPA path of an
// invitation link made before the token moved into the URL fragment.
const InviteURI = "/invite/[redacted]"

// URI hides the token of an old-style invitation link
// (/invite/{token}) from the request log. The SPA fallback serves its shell
// for every spelling the client-side router resolves to that route, so the
// decision is made on the decoded, cleaned path with the first segment
// compared case-insensitively: /INVITE/x, //invite/x, /%69nvite/x and
// /invite/./x are as secret as /invite/x. A match replaces the whole URI,
// query string included, since a token could ride there too. Every other URI
// is returned byte for byte: the API carries invitation tokens in a body and
// invitation ids in paths, neither of which is secret.
//
// A rollout link's path (/rollout/l/{token}, backlog 3.137b, fix round 1
// finding 3) is redacted the same way: its token enrols devices into the
// organization. Any other rollout path keeps its path but loses its query,
// where a pairing code would be a secret too (the calls carry it in the
// body, but a client could put it there).
func URI(uri string) string {
	p := requestPath(uri)
	if IsInviteTokenPath(p) {
		return InviteURI
	}
	if IsRolloutLinkPath(p) {
		return RolloutURI
	}
	if pathStr, q, ok := strings.Cut(uri, "?"); ok && q != "" && (IsRolloutPath(p) || IsSubscriptionLinkPath(p)) {
		return pathStr + "?[redacted]"
	}
	return uri
}

// IsSubscriptionLinkPath reports whether p's last segment is confirm or
// unsubscribe, case-insensitively: a status page subscription link, whose
// token rides in the query (status page subscriptions, plan 5C-3 R6). It
// matches on any host, since a page host serves them at /confirm and
// /unsubscribe; no other route ends in either word.
func IsSubscriptionLinkPath(p string) bool {
	cleaned, _ := cleanSegments(p)
	if len(cleaned) == 0 {
		return false
	}
	last := cleaned[len(cleaned)-1]
	return strings.EqualFold(last, "confirm") || strings.EqualFold(last, "unsubscribe")
}

// RolloutURI is what the request log shows for a rollout link.
const RolloutURI = "/rollout/l/[redacted]"

// cleanSegments are p's segments as the router may see them: from the
// cleaned path, and the raw ones with empty and "." dropped (".." kept),
// so /x/../rollout/l/t and /rollout/l/t/.. are judged like /rollout/l/t.
func cleanSegments(p string) (cleaned, raw []string) {
	for _, s := range strings.Split(strings.TrimPrefix(path.Clean("/"+p), "/"), "/") {
		if s != "" {
			cleaned = append(cleaned, s)
		}
	}
	for _, s := range strings.Split(p, "/") {
		if s != "" && s != "." {
			raw = append(raw, s)
		}
	}
	return cleaned, raw
}

// IsRolloutLinkPath reports whether p carries a rollout link token: the
// segments "rollout", "l" and one more, case-insensitively, in the cleaned
// path or among its own segments.
func IsRolloutLinkPath(p string) bool {
	cleaned, raw := cleanSegments(p)
	for _, segs := range [][]string{cleaned, raw} {
		for i := 0; i+2 < len(segs); i++ {
			if strings.EqualFold(segs[i], "rollout") && strings.EqualFold(segs[i+1], "l") {
				return true
			}
		}
	}
	return false
}

// IsRolloutPath reports whether p is under /rollout/.
func IsRolloutPath(p string) bool {
	cleaned, _ := cleanSegments(p)
	return len(cleaned) > 0 && strings.EqualFold(cleaned[0], "rollout")
}

// requestPath extracts the decoded path from a request URI (origin form, or
// absolute form as a proxy sends it). A URI that does not parse is judged on
// its raw path, so a malformed spelling cannot dodge the redaction.
func requestPath(uri string) string {
	if u, err := url.ParseRequestURI(uri); err == nil {
		return u.Path
	}
	raw, _, _ := strings.Cut(uri, "?")
	return raw
}

// IsInviteTokenPath reports whether p is an invitation link: its cleaned form
// is /invite/{something}, or any of its own segments (empty and "." dropped,
// ".." kept, nothing resolved) is "invite" followed by at least one more. The
// second test covers /invite/{token}/.. and /a/../invite/{token}/.., which
// clean to /invite yet still carry the token in the request line. No API
// route has a segment that is exactly "invite" (they are "invites").
func IsInviteTokenPath(p string) bool {
	seg, rest, ok := strings.Cut(strings.TrimPrefix(path.Clean("/"+p), "/"), "/")
	if ok && rest != "" && strings.EqualFold(seg, "invite") {
		return true
	}
	var segs []string
	for _, s := range strings.Split(p, "/") {
		if s != "" && s != "." {
			segs = append(segs, s)
		}
	}
	for i := 0; i+1 < len(segs); i++ {
		if strings.EqualFold(segs[i], "invite") {
			return true
		}
	}
	return false
}

// Path is p as a log may show it: a rollout link's or an invitation
// link's path replaced by its redacted form, any other path unchanged.
func Path(p string) string {
	switch {
	case IsInviteTokenPath(p):
		return InviteURI
	case IsRolloutLinkPath(p):
		return RolloutURI
	}
	return p
}
