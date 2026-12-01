package statussubs

import (
	"errors"
	"strings"
	"testing"
)

// TestNormalizeAddress (plan R3).
func TestNormalizeAddress(t *testing.T) {
	ok := map[string]string{
		"a@example.com":            "a@example.com",
		"  Jane.Doe@Example.COM  ": "Jane.Doe@example.com",
		"x+tag@sub.example.co.uk":  "x+tag@sub.example.co.uk",
	}
	for in, want := range ok {
		got, err := NormalizeAddress(in)
		if err != nil || got != want {
			t.Errorf("NormalizeAddress(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	bad := []string{
		"", "a", "a@", "@example.com", "a@localhost", "Jane <a@example.com>", "<a@example.com>",
		"a@example.com (comment)", "a b@example.com", "ä@example.com", "a@exämple.com",
		"a@example.com\r\nBcc: b@example.com", "a\x00@example.com", "a@example.com,b@example.com",
		"\"quoted\"@example.com", "a@[192.0.2.1]", "a@example..com", "a@-example.com",
		strings.Repeat("a", 250) + "@example.com",
	}
	for _, in := range bad {
		if got, err := NormalizeAddress(in); !errors.Is(err, ErrInvalidAddress) {
			t.Errorf("NormalizeAddress(%q) = %q, %v; want ErrInvalidAddress", in, got, err)
		}
	}
}
