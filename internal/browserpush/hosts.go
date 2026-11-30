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
// CheckHostPattern (config does), an entry that does not is ignored.
func NewHosts(extra ...string) Hosts {
	ps := slices.Clone(DefaultHosts)
	for _, e := range extra {
		e = asciiLower(strings.TrimSpace(e))
		if CheckHostPattern(e) == nil {
			ps = append(ps, e)
		}
	}
	return Hosts{patterns: ps}
}

// CheckHostPattern refuses a pattern that is not an ASCII host name or
// "*." and a domain (no scheme, port, path, bare wildcard or non-ASCII
// letter, fix round 2, N1).
func CheckHostPattern(p string) error {
	host := strings.TrimPrefix(p, "*.")
	if host == "" || !isASCII(host) || strings.ContainsAny(host, "*/:@ ") || !strings.Contains(host, ".") {
		return fmt.Errorf("%q is not a host name or *.domain", p)
	}
	return nil
}

// isASCII reports whether s has no byte of 0x80 or above.
func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// asciiLower lower-cases A–Z only. strings.ToLower folds Unicode too and
// maps look-alikes onto ASCII (İ to i, the Kelvin sign to k), which would
// let a foreign host pass the list (fix round 2, N1).
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// Allows reports whether endpoint is an https URL on port 443 at an
// allowed host.
func (h Hosts) Allows(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	// The parsed host is percent-decoded already; any byte of 0x80 or
	// above is a name no listed push service has (N1).
	host := u.Hostname()
	if !isASCII(host) {
		return false
	}
	host = asciiLower(host)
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
