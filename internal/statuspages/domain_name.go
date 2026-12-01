package statuspages

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// The custom domain's name (backlog 5.2; plan 5C-2 R1).

const (
	// maxDomainLen keeps TXTName within DNS's 253 characters.
	maxDomainLen = 253 - len(txtPrefix)
	maxDNSLabel  = 63
	txtPrefix    = "_pulsix-status."
)

// DomainRules are the installation's names a custom domain must not take:
// the hosts of the web interface, the rollout links and the status base
// URL (OwnHosts, each a host, host:port or URL), and the status domain
// with everything under it.
type DomainRules struct {
	OwnHosts     []string
	StatusDomain string
}

// TXTName is where the TXT record proving a claim on domain lives.
func TXTName(domain string) string { return txtPrefix + domain }

// NormalizeDomain trims, lower-cases and checks a custom domain (plan R1):
// a plain ASCII DNS name of at least two labels, no A-label, no IP
// address, none of the installation's own hosts and nothing at or under
// the status domain. One trailing dot is dropped.
func NormalizeDomain(raw string, rules DomainRules) (string, error) {
	d := strings.TrimSpace(raw)
	// Refused before lower-casing: strings.ToLower maps some non-ASCII
	// letters to ASCII ones (the Kelvin sign to "k").
	for i := 0; i < len(d); i++ {
		if d[i] >= 0x80 {
			return "", invalid("the domain must be written in plain letters a to z, digits, hyphens and dots; internationalised names are not supported")
		}
	}
	d = strings.TrimSuffix(asciiLower(d), ".")
	if d == "" {
		return "", invalid("the domain is required")
	}
	if len(d) > maxDomainLen {
		return "", invalid(fmt.Sprintf("the domain must be at most %d characters", maxDomainLen))
	}
	labels := strings.Split(d, ".")
	if len(labels) < 2 {
		return "", invalid("the domain must have at least two parts, such as status.example.com")
	}
	for _, l := range labels {
		if msg := checkLabel(l); msg != "" {
			return "", invalid(msg)
		}
	}
	if allDigits(labels[len(labels)-1]) {
		return "", invalid("the domain must be a name, not an IP address")
	}
	// The loopback names (RFC 6761) always name the installation itself
	// (fix round 1, C1).
	if labels[len(labels)-1] == "localhost" {
		return "", invalid("the domain must not be a loopback name")
	}
	for _, h := range rules.OwnHosts {
		if d == ownHost(h) {
			return "", invalid("the domain is this installation's own address")
		}
	}
	if sd := rules.StatusDomain; sd != "" && (d == sd || strings.HasSuffix(d, "."+sd)) {
		return "", invalid("the domain is under this installation's status domain; pages there have their address already")
	}
	return d, nil
}

// checkLabel answers why one label is refused, or "".
func checkLabel(l string) string {
	if l == "" {
		return "the domain must not have empty parts"
	}
	if len(l) > maxDNSLabel {
		return fmt.Sprintf("each part of the domain must be at most %d characters", maxDNSLabel)
	}
	for i := 0; i < len(l); i++ {
		c := l[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return "the domain must be written in letters a to z, digits, hyphens and dots, without scheme, port or path"
		}
	}
	if l[0] == '-' || l[len(l)-1] == '-' {
		return "no part of the domain may start or end with a hyphen"
	}
	// The reserved form of a label (RFC 5891, "xn--" for IDNA A-labels):
	// a browser may show it as Unicode, a homograph of another name (the
	// slug rule of 5A-1).
	if len(l) >= 4 && l[2:4] == "--" {
		return "no part of the domain may have two hyphens as its third and fourth characters"
	}
	return ""
}

func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

// asciiLower lower-cases the ASCII letters of s and nothing else.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

// ownHost is the host of h (a host, host:port or URL), lower-cased,
// without one trailing dot.
func ownHost(h string) string {
	if u, err := url.Parse(h); err == nil && u.Host != "" {
		h = u.Host
	}
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	return strings.TrimSuffix(asciiLower(h), ".")
}
