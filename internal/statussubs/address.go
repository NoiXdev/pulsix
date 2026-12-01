package statussubs

import (
	"fmt"
	"net/mail"
	"strings"
)

// MaxAddress is the longest address accepted (RFC 5321's path limit).
const MaxAddress = 254

// NormalizeAddress checks a visitor's address (plan R3): trimmed, ASCII
// only, at most MaxAddress characters, a bare local@domain with no display
// name, comment, quoting or address literal, a domain of two or more
// labels of letters, digits and inner hyphens. The domain is lower-cased;
// the local part is kept as typed (uniqueness per page ignores case).
func NormalizeAddress(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > MaxAddress {
		return "", ErrInvalidAddress
	}
	for _, c := range []byte(s) {
		if c <= ' ' || c >= 0x7f || strings.IndexByte(`"(),:;<>[\]`, c) >= 0 {
			return "", ErrInvalidAddress
		}
	}
	parsed, err := mail.ParseAddress(s)
	if err != nil || parsed.Name != "" || parsed.Address != s {
		return "", ErrInvalidAddress
	}
	at := strings.LastIndexByte(s, '@')
	local, domain := s[:at], strings.ToLower(s[at+1:])
	if local == "" || !hostName(domain) {
		return "", ErrInvalidAddress
	}
	return local + "@" + domain, nil
}

// hostName reports whether d is two or more DNS labels of letters, digits
// and inner hyphens.
func hostName(d string) bool {
	labels := strings.Split(d, ".")
	if len(labels) < 2 {
		return false
	}
	for _, l := range labels {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for _, c := range []byte(l) {
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return false
			}
		}
	}
	return true
}

// invalid is ErrInvalidInput with a message for the person.
func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidInput, fmt.Sprintf(format, args...))
}
