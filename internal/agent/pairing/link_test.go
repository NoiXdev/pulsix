package pairing

import (
	"errors"
	"net/url"
	"strings"
	"testing"
)

const (
	testCode = "pxp1_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	testCA   = "abababababababababababababababababababababababababababababababab"
)

// linkWith builds a connect link the way the manager does (rollout.AgentURL).
func linkWith(base, code, agent, ca string) string {
	q := url.Values{}
	q.Set("v", "1")
	q.Set("url", base)
	q.Set("code", code)
	q.Set("agent", agent)
	q.Set("ca", ca)
	return "pulsix-agent://enroll?" + q.Encode()
}

func TestParseLink(t *testing.T) {
	l, err := ParseLink("  " + linkWith("https://rollout.example/", testCode, "agents.example:8444", strings.ToUpper(testCA)) + "\n")
	if err != nil {
		t.Fatal(err)
	}
	if l.BaseURL.String() != "https://rollout.example" || l.Host() != "rollout.example" || l.Code != testCode ||
		l.AgentAddr != "agents.example:8444" || l.CAFingerprint != testCA {
		t.Fatalf("link = %+v", l)
	}
	if got := l.endpoint("/rollout/v1/pairing/preview"); got != "https://rollout.example/rollout/v1/pairing/preview" {
		t.Fatalf("endpoint = %q", got)
	}
	// A loopback manager may speak plain HTTP (development, tests).
	if _, err := ParseLink(linkWith("http://127.0.0.1:8080", testCode, "127.0.0.1:8444", testCA)); err != nil {
		t.Fatalf("loopback http: %v", err)
	}
}

func TestParseLinkRefuses(t *testing.T) {
	good := linkWith("https://r.example", testCode, "a.example:8444", testCA)
	for name, raw := range map[string]string{
		"empty":             "",
		"other scheme":      strings.Replace(good, "pulsix-agent://", "https://", 1),
		"other action":      strings.Replace(good, "//enroll?", "//remove?", 1),
		"version 2":         strings.Replace(good, "v=1", "v=2", 1),
		"plain http":        linkWith("http://r.example", testCode, "a.example:8444", testCA),
		"http private addr": linkWith("http://10.0.0.5", testCode, "a.example:8444", testCA),
		"user info":         linkWith("https://u:p@r.example", testCode, "a.example:8444", testCA),
		"base with query":   linkWith("https://r.example/?x=1", testCode, "a.example:8444", testCA),
		"no base host":      linkWith("https:///x", testCode, "a.example:8444", testCA),
		"bad code":          linkWith("https://r.example", "pxp1_short", "a.example:8444", testCA),
		"token not code":    linkWith("https://r.example", "pxa1_"+strings.Repeat("A", 43), "a.example:8444", testCA),
		"agent no port":     linkWith("https://r.example", testCode, "a.example", testCA),
		"agent no host":     linkWith("https://r.example", testCode, ":8444", testCA),
		"agent bad port":    linkWith("https://r.example", testCode, "a.example:http", testCA),
		"short ca":          linkWith("https://r.example", testCode, "a.example:8444", "abcd"),
		"ca not hex":        linkWith("https://r.example", testCode, "a.example:8444", strings.Repeat("z", 64)),
		"repeated param":    good + "&code=" + testCode,
		"too long":          good + "&x=" + strings.Repeat("a", maxLinkLen),
		"fragment":          good + "#x",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseLink(raw); !errors.Is(err, ErrInvalidLink) {
				t.Fatalf("ParseLink(%q) = %v, want ErrInvalidLink", raw, err)
			}
		})
	}
}

func TestLoopbackHost(t *testing.T) {
	for host, want := range map[string]bool{
		"localhost": true, "LOCALHOST": true, "127.0.0.1": true, "127.9.9.9": true, "::1": true,
		"10.0.0.1": false, "example.com": false, "localhost.example.com": false, "": false,
	} {
		if got := loopbackHost(host); got != want {
			t.Errorf("loopbackHost(%q) = %v", host, got)
		}
	}
}

// TestParseLinkHostsAreASCII: the host the confirmation names is always
// its ASCII (punycode) form; a label mixing scripts, an invisible
// character or anything IDNA refuses is not a host (review finding 2).
func TestParseLinkHostsAreASCII(t *testing.T) {
	for raw, want := range map[string]string{
		"https://Rollout.Example":       "rollout.example",
		"https://rollout.example:8443":  "rollout.example:8443",
		"https://аррӏе.com":             "xn--80ak6aa92e.com", // all Cyrillic: shown as punycode
		"https://müller.example":        "xn--mller-kva.example",
		"https://xn--mller-kva.example": "xn--mller-kva.example",
		"https://192.0.2.10":            "192.0.2.10",
		"https://[2001:db8::1]:8443":    "[2001:db8::1]:8443",
	} {
		l, err := ParseLink(linkWith(raw, testCode, "a.example:8444", testCA))
		if err != nil {
			t.Fatalf("%q: %v", raw, err)
		}
		if l.Host() != want {
			t.Fatalf("%q: host %q, want %q", raw, l.Host(), want)
		}
	}
	for name, raw := range map[string]string{
		"cyrillic a in latin": "https://аpple.com",
		"greek o in latin":    "https://gοogle.com",
		"zero width space":    "https://a\u200bb.example",
		"bidi override":       "https://a\u202eb.example",
		"invalid punycode":    "https://xn--zz.example",
		"underscore":          "https://a_b.example",
		"fullwidth dot spoof": "https://evil．example",
	} {
		t.Run(name, func(t *testing.T) {
			if l, err := ParseLink(linkWith(raw, testCode, "a.example:8444", testCA)); !errors.Is(err, ErrInvalidLink) {
				t.Fatalf("ParseLink(%q) = %+v, %v; want ErrInvalidLink", raw, l, err)
			}
		})
	}
}

func TestCanonicalHost(t *testing.T) {
	for in, want := range map[string]string{
		"R.Example": "r.example", "müller.example:8443": "xn--mller-kva.example:8443",
		"[2001:db8::1]:443": "[2001:db8::1]:443", "аpple.com": "", "": "",
	} {
		if got := canonicalHost(in); got != want {
			t.Errorf("canonicalHost(%q) = %q, want %q", in, got, want)
		}
	}
}
