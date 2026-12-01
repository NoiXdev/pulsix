package statuspages

import (
	"errors"
	"strings"
	"testing"
)

// TestNormalizeDomain pins plan 5C-2 R1.
func TestNormalizeDomain(t *testing.T) {
	rules := DomainRules{
		OwnHosts:     []string{"https://pulsix.example.com", "https://rollout.example.com:8445/", "status-base.example.net"},
		StatusDomain: "status.example.com",
	}
	long := strings.Repeat("a", 63)
	for _, c := range []struct {
		in, want string
	}{
		{"status.customer.example", "status.customer.example"},
		{"  Status.Customer.EXAMPLE.  ", "status.customer.example"},
		{"a-b.c1.example", "a-b.c1.example"},
		{"x.example", "x.example"},
		{"pulsix.example.com.evil.example", "pulsix.example.com.evil.example"},
		{"sub.pulsix.example.com", "sub.pulsix.example.com"},
		{long + "." + long + "." + long + "." + strings.Repeat("b", 43) + ".io", long + "." + long + "." + long + "." + strings.Repeat("b", 43) + ".io"},
	} {
		got, err := NormalizeDomain(c.in, rules)
		if err != nil || got != c.want {
			t.Errorf("NormalizeDomain(%q) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}
	for _, in := range []string{
		"",
		"localhost",                          // one label
		"pulsix.localhost",                   // the loopback names (RFC 6761)
		"LocalHost.",                         // the same, spelled differently
		"example.",                           // one label after the dot
		"status..customer.example",           // empty label
		".customer.example",                  // empty first label
		"customer.example..",                 // two trailing dots
		"-a.example",                         // leading hyphen
		"a-.example",                         // trailing hyphen
		"a_b.example",                        // underscore
		"xn--80ak6aa92e.example",             // an A-label (homograph)
		"ab--cd.example",                     // the reserved hyphen positions
		"st\u212Atus.example",                // Kelvin sign lower-cases to k
		"stätus.example",                     // a U-label
		"1.2.3.4",                            // IPv4
		"0x7f.1",                             // IPv4 in another spelling
		"10.0.0.010",                         // IPv4 with a leading zero
		"[::1]",                              // IPv6
		"::1",                                // IPv6
		"status.customer.example:443",        // port
		"https://status.customer.example",    // URL
		"status.customer.example/path",       // path
		"*.customer.example",                 // wildcard
		"status customer.example",            // space
		"pulsix.example.com",                 // the web interface's host
		"PULSIX.example.com.",                // the same, spelled differently
		"rollout.example.com",                // the rollout links' host
		"status-base.example.net",            // the status base URL's host
		"status.example.com",                 // the status domain
		"acme.status.example.com",            // under the status domain
		"deep.acme.status.example.com",       // deeper under it
		strings.Repeat("a", 64) + ".example", // label too long
		long + "." + long + "." + long + "." + strings.Repeat("b", 44) + ".io", // 239 characters
	} {
		if got, err := NormalizeDomain(in, rules); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("NormalizeDomain(%q) = %q, %v; want ErrInvalidInput", in, got, err)
		}
	}
}

// TestNormalizeDomainWithoutStatusDomain: no status domain refuses nothing
// on its account.
func TestNormalizeDomainWithoutStatusDomain(t *testing.T) {
	if got, err := NormalizeDomain("acme.status.example.com", DomainRules{}); err != nil || got != "acme.status.example.com" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestTXTName(t *testing.T) {
	if got := TXTName("status.customer.example"); got != "_pulsix-status.status.customer.example" {
		t.Fatalf("TXTName = %q", got)
	}
}
