package browserpush

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// DefaultHosts are the browsers' push services a subscription may name
// (fix round 1, F2, coordinator's ruling): a pattern is a host, or "*."
// and a domain for any host below it.
var DefaultHosts = []string{"fcm.googleapis.com", "*.push.apple.com", "updates.push.services.mozilla.com", "*.notify.windows.com"}

// Hosts decides which push endpoints the manager sends to: https on port
// 443 at one of DefaultHosts or an installation's extra hosts
// (PULSIX_PUSH_EXTRA_HOSTS). A person, not an administrator, names an
// endpoint, so without it any signed-in user could make the manager post
// to any address.
type Hosts struct{ patterns []string }

// NewHosts is DefaultHosts plus extra; each extra pattern must pass
// CheckHostPattern.
func NewHosts(extra ...string) Hosts {
	ps := slices.Clone(DefaultHosts)
	for _, e := range extra {
		ps = append(ps, strings.ToLower(strings.TrimSpace(e)))
	}
	return Hosts{patterns: ps}
}

// CheckHostPattern refuses a pattern that is not a host name or "*." and
// a domain (no scheme, port, path or bare wildcard).
func CheckHostPattern(p string) error {
	host := strings.TrimPrefix(p, "*.")
	if host == "" || strings.ContainsAny(host, "*/:@ ") || !strings.Contains(host, ".") {
		return fmt.Errorf("%q is not a host name or *.domain", p)
	}
	return nil
}

// Allows reports whether endpoint is an https URL on port 443 at an
// allowed host.
func (h Hosts) Allows(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, p := range h.patterns {
		if domain, ok := strings.CutPrefix(p, "*."); ok {
			if strings.HasSuffix(host, "."+domain) {
				return true
			}
		} else if host == p {
			return true
		}
	}
	return false
}
