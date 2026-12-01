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

// checkSafe reports the first thing in out that a renderer of the subset
// must never write: a tag or attribute outside the allow-list, a link
// whose target is not https, http or mailto, a quote or '>' in text, or
// unbalanced tags.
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
				href := strings.ToLower(html.UnescapeString(m[1]))
				if !strings.HasPrefix(href, "https://") && !strings.HasPrefix(href, "http://") && !strings.HasPrefix(href, "mailto:") {
					return fmt.Errorf("link target %q", m[1])
				}
				tag = "a"
			}
			switch {
			case tag == "br":
			case strings.HasPrefix(tag, "/"):
				if len(stack) == 0 || stack[len(stack)-1] != tag[1:] {
					return fmt.Errorf("unbalanced </%s> at %d in %q", tag[1:], i, out)
				}
				stack = stack[:len(stack)-1]
			default:
				stack = append(stack, tag)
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

// FuzzRender (plan 5B R14): whatever an author types, the output holds
// only the allowed tags in their exact form, links only to https, http
// and mailto, no unescaped quote or '>', balanced tags, and valid UTF-8
// for valid input.
func FuzzRender(f *testing.F) {
	for _, s := range []string{
		"", "plain", "**b** *i* `c`", "- a\n- b", "[x](https://e.com)", "[x](javascript:alert(1))",
		"<script>alert(1)</script>", `[a](https://e.com/" onclick="x)`, "***a***", "**`a`**", "[**a**](mailto:x@y)",
		"[a](https://e.com)](https://f.com)", "*a **b** c*", "\r\n\r\n- \n-", "[](https://e.com)", "&lt;b&gt;",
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
