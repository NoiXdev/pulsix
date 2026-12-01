package safemd

import "testing"

// TestPlain: the subset as plain text for e-mail (plan 5C-3 R13): markup
// dropped, list items kept, links followed by their target, raw HTML as
// the text it was typed as, blocks a blank line apart.
func TestPlain(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"We are **looking** into *it*.", "We are looking into it."},
		{"line one\nline two", "line one\nline two"},
		{"We are **looking** into it.\n- web\n- db\n\nSee [status](https://x.example/a?b=1&c=2).",
			"We are looking into it.\n\n- web\n- db\n\nSee status (https://x.example/a?b=1&c=2)."},
		{"[https://x.example](https://x.example)", "https://x.example"},
		{"Mail [ops@x.example](mailto:ops@x.example)", "Mail ops@x.example"},
		{"<script>alert(1)</script> & `code`", "<script>alert(1)</script> & code"},
		{"[bad](javascript:alert(1))", "[bad](javascript:alert(1))"},
		{"a\n\n\n\nb", "a\n\nb"},
	}
	for _, c := range cases {
		if got := Plain(c.in); got != c.want {
			t.Errorf("Plain(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
