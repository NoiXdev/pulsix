package jpath_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/jpath"
)

// TestParseUnicodeEscapes: escapes in either case and a surrogate pair
// select the member they spell.
func TestParseUnicodeEscapes(t *testing.T) {
	doc := decode(t, `{"ä": 1, "É": 2, "😀": 3}`)
	for path, want := range map[string]string{
		`$['\u00e4']`:       "1",
		`$["\u00C9"]`:       "2",
		`$['\uD83D\uDE00']`: "3",
		`$['\ud83d\ude00']`: "3",
	} {
		p, err := jpath.Parse(path)
		if err != nil {
			t.Fatalf("Parse(%q): %v", path, err)
		}
		got, _, err := p.Select(t.Context(), doc, budget)
		if err != nil || len(got) != 1 || fmt.Sprint(got[0]) != want {
			t.Errorf("Select(%q) = %v, %v; want [%s]", path, got, err, want)
		}
	}
}

// TestParseRefusesMoreEdges: the parser's refusals inside filters, in
// numbers, strings and escapes that the main table does not reach.
func TestParseRefusesMoreEdges(t *testing.T) {
	for path, why := range map[string]string{
		"$[-]":                 "expected a digit",
		`$['\`:                 "the string is not closed",
		`$['\uD83D\u0041']`:    "a high surrogate without a low one",
		`$['\u12`:              "\\u needs four hex digits",
		"$[?@.a || @.b == 01]": "a number has no leading zero",
		"$[?@.a && @.b == 01]": "a number has no leading zero",
		"$[?(@.a == 01)]":      "a number has no leading zero",
		"$[?!(@.a == 01)]":     "a number has no leading zero",
		"$[?@.1a]":             "expected a name",
		"$[?@[":                "expected a name or an index",
		"$[?@['a]":             "the string is not closed",
		"$[?@[01]]":            "an index has no leading zero",
		"$[?@[x]]":             "expected a name or an index",
		"$[?@[0:1]]":           "slices are not supported",
		"$[?@[0 x]]":           "expected ]",
		"$[?@.a ==":            "expected a literal",
		"$[?@.a == -x]":        "expected a digit",
	} {
		_, err := jpath.Parse(path)
		if err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("Parse(%q) = %v, want an error saying %q", path, err, why)
		}
	}
}
