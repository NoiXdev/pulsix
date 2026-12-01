// Package safemd renders the small Markdown subset incident updates are
// written in (backlog 5.6; spec docs/superpowers/specs/2026-12-01-status-
// pages-design.md, "5B: incidents"; plan docs/superpowers/plans/2026-12-01-
// status-pages-5B-incidents.md R14) to HTML that is safe on a public page:
// paragraphs, line breaks, **bold**, *italic*, `code`, "- " lists and links
// to https, http and mailto targets. Everything else, raw HTML included, is
// escaped text.
//
// The public status page and the admin API's preview both call Render, so
// what an author previews is byte for byte what visitors get. FuzzRender
// pins that the output never holds a tag or attribute outside the
// allow-list.
package safemd

import (
	"html"
	"strings"
)

// maxDepth bounds nested emphasis and links; deeper delimiters stay text.
const maxDepth = 8

// linkRel is every link's rel: no ranking credit, no window.opener, no
// referrer.
const linkRel = "nofollow noopener noreferrer"

// Render renders src. Blocks are separated by blank lines: consecutive
// lines starting with "- " form a list, other lines a paragraph whose
// lines are joined by <br>. The result is "" for blank input.
func Render(src string) string {
	src = strings.ReplaceAll(strings.ReplaceAll(src, "\r\n", "\n"), "\r", "\n")
	var b strings.Builder
	var para, list []string
	flush := func() {
		if len(para) > 0 {
			block(&b)
			b.WriteString("<p>")
			for i, l := range para {
				if i > 0 {
					b.WriteString("<br>")
				}
				b.WriteString(inline(l, 0, false))
			}
			b.WriteString("</p>")
			para = nil
		}
		if len(list) > 0 {
			block(&b)
			b.WriteString("<ul>")
			for _, l := range list {
				b.WriteString("<li>" + inline(l, 0, false) + "</li>")
			}
			b.WriteString("</ul>")
			list = nil
		}
	}
	for _, line := range strings.Split(src, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
			flush()
		case strings.HasPrefix(line, "- "):
			if len(para) > 0 {
				flush()
			}
			list = append(list, strings.TrimSpace(line[2:]))
		default:
			if len(list) > 0 {
				flush()
			}
			para = append(para, line)
		}
	}
	flush()
	return b.String()
}

// block separates a block from the one before it.
func block(b *strings.Builder) {
	if b.Len() > 0 {
		b.WriteByte('\n')
	}
}

// inline renders one line's inline markup. noLink is set inside a link's
// text, where another link would nest.
func inline(s string, depth int, noLink bool) string {
	var b strings.Builder
	text := 0 // start of the plain run not yet written
	emit := func(upto int, markup string) {
		b.WriteString(html.EscapeString(s[text:upto]))
		b.WriteString(markup)
	}
	for i := 0; i < len(s); {
		switch s[i] {
		case '`':
			if j := strings.IndexByte(s[i+1:], '`'); j > 0 {
				emit(i, "<code>"+html.EscapeString(s[i+1:i+1+j])+"</code>")
				i += j + 2
				text = i
				continue
			}
		case '*':
			if depth >= maxDepth {
				break
			}
			if strings.HasPrefix(s[i:], "**") {
				if j := strings.Index(s[i+2:], "**"); j > 0 && tight(s[i+2:i+2+j]) {
					emit(i, "<strong>"+inline(s[i+2:i+2+j], depth+1, noLink)+"</strong>")
					i += j + 4
					text = i
					continue
				}
				break
			}
			if j := strings.IndexByte(s[i+1:], '*'); j > 0 && tight(s[i+1:i+1+j]) {
				emit(i, "<em>"+inline(s[i+1:i+1+j], depth+1, noLink)+"</em>")
				i += j + 2
				text = i
				continue
			}
		case '[':
			if noLink || depth >= maxDepth {
				break
			}
			if label, target, n, ok := link(s[i:]); ok {
				emit(i, `<a href="`+html.EscapeString(target)+`" rel="`+linkRel+`">`+inline(label, depth+1, true)+"</a>")
				i += n
				text = i
				continue
			}
		}
		i++
	}
	emit(len(s), "")
	return b.String()
}

// tight reports whether emphasis content is non-empty and does not start
// or end with white space ("a * b * c" stays text).
func tight(s string) bool {
	return s != "" && !isSpace(s[0]) && !isSpace(s[len(s)-1])
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' }

// link parses "[label](target)" at the start of s: the label without
// brackets, the target, and the length consumed. ok is false when s does
// not start with one, the label is empty or holds a bracket, or the target
// is not allowed (allowedTarget).
func link(s string) (label, target string, n int, ok bool) {
	end := strings.IndexByte(s, ']')
	if end <= 1 || strings.IndexByte(s[1:end], '[') >= 0 || end+1 >= len(s) || s[end+1] != '(' {
		return "", "", 0, false
	}
	close := targetEnd(s[end+2:])
	if close < 0 {
		return "", "", 0, false
	}
	target = s[end+2 : end+2+close]
	if !allowedTarget(target) {
		return "", "", 0, false
	}
	return s[1:end], target, end + 3 + close, true
}

// targetEnd is the index of the ')' that closes a link target in s, or
// -1. Parentheses inside the target nest (fix round 1, finding 5), so
// "https://e.com/a_(b)" stays whole.
func targetEnd(s string) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			if depth == 0 {
				return i
			}
			depth--
		}
	}
	return -1
}

// allowedTarget is the spec's link rule: an https, http or mailto target
// with something after the scheme, and without white space, control
// characters, quotes, angle brackets, backslashes or backticks, so the
// attribute reads the same to every parser. The scheme is compared byte
// for byte with ASCII-only case folding: Unicode folding would let
// "ma\u0130lto:" through, which a browser reads as a relative URL (fix
// round 1, finding 1).
func allowedTarget(t string) bool {
	n := 0
	for _, scheme := range []string{"https://", "http://", "mailto:"} {
		if asciiPrefix(t, scheme) {
			n = len(scheme)
			break
		}
	}
	if n == 0 || len(t) == n {
		return false
	}
	for _, r := range t {
		if r <= ' ' || r == 0x7f || (r >= 0x80 && r <= 0x9f) || strings.ContainsRune("\"'<>\\`", r) {
			return false
		}
	}
	return true
}

// asciiPrefix reports whether s starts with prefix (lower-case ASCII),
// with only the ASCII letters A-Z folded.
func asciiPrefix(s, prefix string) bool {
	if len(s) < len(prefix) {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		b := s[i]
		if 'A' <= b && b <= 'Z' {
			b += 'a' - 'A'
		}
		if b != prefix[i] {
			return false
		}
	}
	return true
}
