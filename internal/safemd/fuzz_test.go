package safemd

import (
	"fmt"
	"html"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

// allowedTag is every tag Render may write, in its exact form (plan 5B
// R14): no other tag, and no attribute but href and rel on a link.
var allowedTag = regexp.MustCompile(`^<(?:/?(?:p|ul|li|strong|em|code|a)|br|a href="([^"<>]*)" rel="nofollow noopener noreferrer")>`)

// safeScheme is the link rule written independently of the renderer: an
// https, http or mailto scheme spelled in ASCII letters of either case,
// spelled out byte by byte (no (?i), which folds Unicode: fix round 1,
// finding 1), followed by something.
var safeScheme = regexp.MustCompile(`^(?:[hH][tT][tT][pP][sS]?://|[mM][aA][iI][lL][tT][oO]:).`)

var inlines = map[string]bool{"strong": true, "em": true, "code": true, "a": true}

// checkHref is the oracle's rule for a decoded link target: an allowed
// scheme, and no white space, control character, quote, angle bracket,
// backslash or backtick anywhere.
func checkHref(href string) error {
	if !safeScheme.MatchString(href) {
		return fmt.Errorf("link target %q", href)
	}
	for _, r := range href {
		if r <= ' ' || r == 0x7f || (r >= 0x80 && r <= 0x9f) || strings.ContainsRune("\"'<>\\`", r) {
			return fmt.Errorf("link target %q holds %q", href, r)
		}
	}
	return nil
}

// checkNesting is where tag may open inside parent ("" at the top):
// paragraphs and lists only at the top, items only directly in a list,
// inline tags only in a paragraph, an item or another inline tag, never a
// link in a link.
func checkNesting(tag string, stack []string) error {
	parent := ""
	if len(stack) > 0 {
		parent = stack[len(stack)-1]
	}
	switch {
	case tag == "p" || tag == "ul":
		if parent != "" {
			return fmt.Errorf("<%s> inside <%s>", tag, parent)
		}
	case tag == "li":
		if parent != "ul" {
			return fmt.Errorf("<li> inside <%s>", parent)
		}
	case inlines[tag] || tag == "br":
		if parent == "" || parent == "ul" {
			return fmt.Errorf("<%s> outside a paragraph or item", tag)
		}
		if tag == "a" {
			for _, s := range stack {
				if s == "a" {
					return fmt.Errorf("<a> inside <a>")
				}
			}
		}
	}
	return nil
}

// checkSafe reports the first thing in out that a renderer of the subset
// must never write: a tag or attribute outside the allow-list, a link
// whose target breaks checkHref, a quote or '>' in text, tags in the
// wrong place, or unbalanced tags.
func checkSafe(out string) error {
	var stack []string
	for i := 0; i < len(out); {
		switch out[i] {
		case '<':
			m := allowedTag.FindStringSubmatch(out[i:])
			if m == nil {
				return fmt.Errorf("tag outside the allow-list at %d: %.40q", i, out[i:])
			}
			tag := strings.Trim(m[0], "<>")
			if strings.HasPrefix(tag, "a ") {
				if err := checkHref(html.UnescapeString(m[1])); err != nil {
					return err
				}
				tag = "a"
			}
			switch {
			case strings.HasPrefix(tag, "/"):
				if len(stack) == 0 || stack[len(stack)-1] != tag[1:] {
					return fmt.Errorf("unbalanced </%s> at %d in %q", tag[1:], i, out)
				}
				stack = stack[:len(stack)-1]
			default:
				if err := checkNesting(tag, stack); err != nil {
					return fmt.Errorf("%w at %d in %q", err, i, out)
				}
				if tag != "br" {
					stack = append(stack, tag)
				}
			}
			i += len(m[0])
		case '>', '"', '\'':
			return fmt.Errorf("unescaped %q in text at %d: %q", out[i], i, out)
		default:
			i++
		}
	}
	if len(stack) > 0 {
		return fmt.Errorf("unclosed %v in %q", stack, out)
	}
	return nil
}

// TestCheckSafeCatches: the oracle refuses what an unsafe renderer could
// write, including the Unicode-folded scheme that once got through
// (fix round 1, findings 1 and 6).
func TestCheckSafeCatches(t *testing.T) {
	const rel = ` rel="nofollow noopener noreferrer"`
	for _, bad := range []string{
		`<p><a href="maİlto:foo"` + rel + `>x</a></p>`,
		`<p><a href="javascript:x"` + rel + `>x</a></p>`,
		`<p><a href="https://e.com/a b"` + rel + `>x</a></p>`,
		`<p><a href="https://e.com/a&#92;b"` + rel + `>x</a></p>`,
		`<p><a href="https://e.com"` + rel + `><a href="https://f.com"` + rel + `>x</a></a></p>`,
		`<li>x</li>`,
		`<p><ul><li>x</li></ul></p>`,
		`<strong>x</strong>`,
		`<p><strong><p>x</p></strong></p>`,
		`<p><script></p>`,
		`<p>"</p>`,
	} {
		if checkSafe(bad) == nil {
			t.Errorf("checkSafe accepts %q", bad)
		}
	}
}

// FuzzRender (plan 5B R14): whatever an author types, the output holds
// only the allowed tags in their exact form and place, links only to
// https, http and mailto, no unescaped quote or '>', balanced tags, and
// valid UTF-8 for valid input.
func FuzzRender(f *testing.F) {
	for _, s := range []string{
		"", "plain", "**b** *i* `c`", "- a\n- b", "[x](https://e.com)", "[x](javascript:alert(1))",
		"<script>alert(1)</script>", `[a](https://e.com/" onclick="x)`, "***a***", "**`a`**", "[**a**](mailto:x@y)",
		"[a](https://e.com)](https://f.com)", "*a **b** c*", "\r\n\r\n- \n-", "[](https://e.com)", "&lt;b&gt;",
		"[x](ma\u0130lto:foo)", "[x](http\u017f://e.com)", "[x](\u212aelvin:x)", "[x](HTTPS://E.COM)",
		"[x](%68ttps://e.com)", "[x](&#104;ttps://e.com)", "[x](https://e.com/a_(b))", "[x](https://e.com/((a)))",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		out := Render(in)
		if err := checkSafe(out); err != nil {
			t.Fatalf("Render(%q) = %q: %v", in, out, err)
		}
		if utf8.ValidString(in) && !utf8.ValidString(out) {
			t.Fatalf("Render(%q) is not valid UTF-8", in)
		}
	})
}
