package twilio

import (
	"strings"
	"testing"
)

// TestClipToFitsWithTheEllipsis: a text over the room loses runes from
// the end until it fits with "..." added, measured in the encoding's own
// units; a text that fits is kept whole.
func TestClipToFitsWithTheEllipsis(t *testing.T) {
	tests := []struct {
		name string
		in   string
		n    int
		size func(string) int
		want string
	}{
		{name: "fits", in: "disk full", n: 9, size: septets, want: "disk full"},
		{name: "GSM-7", in: "disk full on web-1", n: 10, size: septets, want: "disk fu..."},
		// "€" is two septets: the cut makes room for it and the dots.
		{name: "GSM-7 extension", in: "cost €€€€", n: 10, size: septets, want: "cost €..."},
		// "𝄞" is two UTF-16 units.
		{name: "UCS-2", in: "Störung 𝄞𝄞𝄞", n: 13, size: units, want: "Störung 𝄞..."},
		{name: "no room at all", in: "abc", n: 2, size: septets, want: "..."},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := clipTo(tc.in, tc.n, tc.size)
			if got != tc.want {
				t.Fatalf("clipTo(%q, %d) = %q; want %q", tc.in, tc.n, got, tc.want)
			}
			if tc.size(got) > tc.n && strings.TrimSuffix(got, "...") != "" {
				t.Fatalf("clipTo(%q, %d) = %q is %d units", tc.in, tc.n, got, tc.size(got))
			}
		})
	}
}
