// Package pairing connects an unenrolled agent to an organization through
// a rollout link (backlog 3.137c, plan
// docs/superpowers/plans/2026-11-30-agent-pairing-3.137c.md): the connect
// link (pulsix-agent://enroll?…, also the connect string), the two
// pairing calls the manager offers (3.137b R4), the requests the loopback
// page and the hand-off socket create, the confirmation page itself, and
// the pairing record the agent keeps.
//
// Nothing here enrols: a confirmed request hands the loop a Result with
// the exchanged enrolment token, and the loop enrols through its usual
// token flow, which pins the manager's CA.
package pairing

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/idna"
)

// ErrInvalidLink marks a connect link that is not one.
var ErrInvalidLink = errors.New("not a valid connect link")

// maxLinkLen bounds a pasted connect string.
const maxLinkLen = 2048

// codePrefix names a pairing code (internal/rollout/token.go).
const codePrefix = "pxp1_"

// Link is a parsed connect link (3.137b R4).
type Link struct {
	// BaseURL is the rollout base URL, without a trailing slash: https,
	// or http on a loopback host.
	BaseURL *url.URL
	// Code is the single-use pairing code.
	Code string
	// AgentAddr is the manager's agent endpoint, host:port.
	AgentAddr string
	// CAFingerprint is the lower-case hex SHA-256 of the manager's CA.
	CAFingerprint string
}

// Host is the rollout base URL's host (with a port when it names one):
// what the confirmation names and what the manager's answer must repeat.
func (l Link) Host() string { return l.BaseURL.Host }

// endpoint is the URL of a path below the rollout base URL.
func (l Link) endpoint(path string) string { return l.BaseURL.String() + path }

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidLink, fmt.Sprintf(format, args...))
}

// ParseLink parses a connect link or connect string.
func ParseLink(raw string) (Link, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > maxLinkLen {
		return Link{}, invalid("empty or too long")
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "pulsix-agent") || !strings.EqualFold(u.Host, "enroll") ||
		(u.Path != "" && u.Path != "/") || u.Fragment != "" || u.User != nil {
		return Link{}, invalid("not a pulsix-agent://enroll link")
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return Link{}, invalid("unreadable parameters")
	}
	one := func(name string) (string, error) {
		v := q[name]
		if len(v) != 1 || v[0] == "" {
			return "", invalid("%s must appear once", name)
		}
		return v[0], nil
	}
	if v, err := one("v"); err != nil || v != "1" {
		return Link{}, invalid("unknown link version")
	}
	var l Link
	base, err := one("url")
	if err != nil {
		return Link{}, err
	}
	if l.BaseURL, err = baseURL(base); err != nil {
		return Link{}, err
	}
	if l.Code, err = one("code"); err != nil {
		return Link{}, err
	}
	if !validCode(l.Code) {
		return Link{}, invalid("malformed pairing code")
	}
	if l.AgentAddr, err = one("agent"); err != nil {
		return Link{}, err
	}
	if !validHostPort(l.AgentAddr) {
		return Link{}, invalid("the agent address must be host:port")
	}
	ca, err := one("ca")
	if err != nil {
		return Link{}, err
	}
	if l.CAFingerprint, err = fingerprint(ca); err != nil {
		return Link{}, err
	}
	return l, nil
}

// baseURL validates the rollout base URL (3.137b R5): https, or http on
// a loopback host; a host; no user, query or fragment.
func baseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return nil, invalid("the manager URL is malformed")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
	case "http":
		if !loopbackHost(u.Hostname()) {
			return nil, invalid("the manager URL must use https")
		}
	default:
		return nil, invalid("the manager URL must use https")
	}
	host, err := asciiHost(u.Hostname())
	if err != nil {
		return nil, err
	}
	if port := u.Port(); port != "" {
		u.Host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		u.Host = "[" + host + "]"
	} else {
		u.Host = host
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u, nil
}

// asciiHost is the host as the confirmation names it and the agent dials
// it: an IP address, or a DNS name in its ASCII form, internationalised
// labels as punycode (review finding 2). A name whose labels mix scripts
// (a Cyrillic "а" among Latin letters), carries invisible or format
// characters, or that IDNA maps to something else than its lower-case
// self (a full-width dot) is refused: the person confirming must see the
// host the agent connects to.
func asciiHost(host string) (string, error) {
	if a, err := netip.ParseAddr(host); err == nil && a.Zone() == "" {
		return a.String(), nil
	}
	lower := strings.ToLower(host)
	ascii, err := idna.Lookup.ToASCII(lower)
	if err != nil || !validServerName(ascii) {
		return "", invalid("the manager's host name is not a valid host name")
	}
	uni, err := idna.Lookup.ToUnicode(ascii)
	if err != nil || (uni != lower && ascii != lower) {
		return "", invalid("the manager's host name is not in a canonical form")
	}
	for _, label := range strings.Split(uni, ".") {
		if mixedScripts(label) {
			return "", invalid("the manager's host name mixes scripts")
		}
	}
	return ascii, nil
}

// mixedScripts reports a label whose letters come from more than one
// script (digits and hyphens belong to none).
func mixedScripts(label string) bool {
	var first *unicode.RangeTable
	for _, r := range label {
		if !unicode.IsLetter(r) {
			continue
		}
		var script *unicode.RangeTable
		for _, t := range unicode.Scripts {
			if unicode.Is(t, r) {
				script = t
				break
			}
		}
		if script == nil {
			return true
		}
		if first == nil {
			first = script
		} else if script != first {
			return true
		}
	}
	return false
}

// validCode is the pairing code's shape: pxp1_ and 32 bytes base64url.
func validCode(code string) bool {
	body, ok := strings.CutPrefix(code, codePrefix)
	if !ok {
		return false
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(body)
	return err == nil && len(b) == 32
}

// validHostPort is host:port with a host and a numeric port.
func validHostPort(addr string) bool {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host == "" || !validServerName(host) {
		return false
	}
	n, err := strconv.Atoi(port)
	return err == nil && n > 0 && n < 65536
}

// validServerName is a DNS name or an IP address, nothing a TLS
// verification could trip over.
func validServerName(name string) bool {
	if _, err := netip.ParseAddr(name); err == nil {
		return true
	}
	if name == "" || len(name) > 253 {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		for _, r := range label {
			if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' {
				return false
			}
		}
	}
	return true
}

// fingerprint normalises a CA fingerprint: 64 hex characters, lower case.
func fingerprint(s string) (string, error) {
	s = strings.ToLower(s)
	if b, err := hex.DecodeString(s); err != nil || len(b) != 32 {
		return "", invalid("malformed CA fingerprint")
	}
	return s, nil
}

// loopbackHost reports whether host names this machine's loopback.
func loopbackHost(host string) bool {
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	a, err := netip.ParseAddr(host)
	return err == nil && a.Zone() == "" && a.Unmap().IsLoopback()
}
