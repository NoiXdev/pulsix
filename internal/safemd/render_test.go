package safemd

import "testing"

// TestRender (plan 5B R14) pins the subset: what is rendered, and that
// everything else, raw HTML and unsafe links included, stays text.
func TestRender(t *testing.T) {
	const rel = ` rel="nofollow noopener noreferrer"`
	cases := []struct{ name, in, want string }{
		{"empty", "", ""},
		{"blank lines only", "\n \n\t\n", ""},
		{"paragraph", "We are looking into it.", "<p>We are looking into it.</p>"},
		{"line break", "One\nTwo", "<p>One<br>Two</p>"},
		{"crlf", "One\r\nTwo", "<p>One<br>Two</p>"},
		{"paragraphs", "One\n\nTwo", "<p>One</p>\n<p>Two</p>"},
		{"bold", "a **b** c", "<p>a <strong>b</strong> c</p>"},
		{"italic", "a *b* c", "<p>a <em>b</em> c</p>"},
		{"bold with italic inside", "**a *b* c**", "<p><strong>a <em>b</em> c</strong></p>"},
		{"code is literal", "run `**x** <b>`", "<p>run <code>**x** &lt;b&gt;</code></p>"},
		{"unclosed code", "a ` b", "<p>a ` b</p>"},
		{"unclosed bold", "**a", "<p>**a</p>"},
		{"spaced delimiters stay", "a * b * c", "<p>a * b * c</p>"},
		{"list", "- one\n- **two**", "<ul><li>one</li><li><strong>two</strong></li></ul>"},
		{"list after paragraph", "Affected:\n- web\n- mail\nThanks", "<p>Affected:</p>\n<ul><li>web</li><li>mail</li></ul>\n<p>Thanks</p>"},
		{"https link", "see [status](https://example.com/a?b=1&c=2)", `<p>see <a href="https://example.com/a?b=1&amp;c=2"` + rel + `>status</a></p>`},
		{"http link", "[x](http://example.com)", `<p><a href="http://example.com"` + rel + `>x</a></p>`},
		{"mailto link", "[mail us](mailto:ops@example.com)", `<p><a href="mailto:ops@example.com"` + rel + `>mail us</a></p>`},
		{"upper-case scheme", "[x](HTTPS://example.com)", `<p><a href="HTTPS://example.com"` + rel + `>x</a></p>`},
		{"bold link text", "[**x**](https://e.com)", `<p><a href="https://e.com"` + rel + `><strong>x</strong></a></p>`},
		{"no link in a link", "[a [b](https://e.com)](https://f.com)", "<p>[a " + `<a href="https://e.com"` + rel + ">b</a>](https://f.com)</p>"},
		{"javascript link", "[x](javascript:alert(1))", "<p>[x](javascript:alert(1))</p>"},
		{"data link", "[x](data:text/html,hi)", "<p>[x](data:text/html,hi)</p>"},
		{"relative link", "[x](/admin)", "<p>[x](/admin)</p>"},
		{"entity scheme", "[x](&#106;avascript:1)", "<p>[x](&amp;#106;avascript:1)</p>"},
		{"quote in url", `[x](https://e.com/"onmouseover=1)`, "<p>[x](https://e.com/&#34;onmouseover=1)</p>"},
		{"space in url", "[x](https://e.com/a b)", "<p>[x](https://e.com/a b)</p>"},
		{"bare scheme", "[x](https://)", "<p>[x](https://)</p>"},
		{"raw html", `<script>alert(1)</script><img src=x onerror="y">`, "<p>&lt;script&gt;alert(1)&lt;/script&gt;&lt;img src=x onerror=&#34;y&#34;&gt;</p>"},
		{"heading stays text", "# Title", "<p># Title</p>"},
		{"ampersand", "R&D", "<p>R&amp;D</p>"},
	}
	for _, c := range cases {
		if got := Render(c.in); got != c.want {
			t.Errorf("%s: Render(%q)\n got %q\nwant %q", c.name, c.in, got, c.want)
		}
	}
}

// TestRenderDeepNesting: nesting stops at maxDepth, the rest is text,
// and the output stays balanced.
func TestRenderDeepNesting(t *testing.T) {
	in := ""
	for range 20 {
		in += "**a "
	}
	in += "b"
	for range 20 {
		in += " a**"
	}
	if err := checkSafe(Render(in)); err != nil {
		t.Fatal(err)
	}
}
