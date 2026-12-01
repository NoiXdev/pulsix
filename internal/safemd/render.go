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

// maxTarget is the longest link target in bytes; a longer one stays text.
const maxTarget = 2048

// linkRel is every link's rel: no ranking credit, no window.opener, no
// referrer.
const linkRel = "nofollow noopener noreferrer"

// Render renders src. Blocks are separated by blank lines: consecutive
// lines starting with "- " form a list, other lines a paragraph whose
// lines are joined by <br>. The result is "" for blank input.
func Render(src string) string {
	return (&renderer{}).render(src)
}

// renderer is one Render call. steps counts the bytes it inspects, so a
// test can pin that rendering is linear without a clock (5B fix round 3,
// R2-1); Render discards it.
type renderer struct {
	steps int
}

// indexByte is strings.IndexByte, counting the bytes it looks at.
func (r *renderer) indexByte(s string, c byte) int {
	j := strings.IndexByte(s, c)
	if j < 0 {
		r.steps += len(s)
	} else {
		r.steps += j + 1
	}
	return j
}

// index is strings.Index, counting the bytes it looks at.
func (r *renderer) index(s, sub string) int {
	j := strings.Index(s, sub)
	if j < 0 {
		r.steps += len(s)
	} else {
		r.steps += j + len(sub)
	}
	return j
}

// escape is html.EscapeString, counting the bytes it reads.
func (r *renderer) escape(s string) string {
	r.steps += len(s)
	return html.EscapeString(s)
}

func (r *renderer) render(src string) string {
	r.steps += 2 * len(src) // the line ending fold and the split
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
				b.WriteString(r.inline(l, 0, false))
			}
			b.WriteString("</p>")
			para = nil
		}
		if len(list) > 0 {
			block(&b)
			b.WriteString("<ul>")
			for _, l := range list {
				b.WriteString("<li>" + r.inline(l, 0, false) + "</li>")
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
func (r *renderer) inline(s string, depth int, noLink bool) string {
	var b strings.Builder
	links := linkScan{r: r, s: s, closeAt: -1, openAt: -1}
	text := 0 // start of the plain run not yet written
	emit := func(upto int, markup string) {
		b.WriteString(r.escape(s[text:upto]))
		b.WriteString(markup)
	}
	for i := 0; i < len(s); {
		r.steps++
		switch s[i] {
		case '`':
			if j := r.indexByte(s[i+1:], '`'); j > 0 {
				emit(i, "<code>"+r.escape(s[i+1:i+1+j])+"</code>")
				i += j + 2
				text = i
				continue
			}
		case '*':
			if depth >= maxDepth {
				break
			}
			if strings.HasPrefix(s[i:], "**") {
				if j := r.index(s[i+2:], "**"); j > 0 && tight(s[i+2:i+2+j]) {
					emit(i, "<strong>"+r.inline(s[i+2:i+2+j], depth+1, noLink)+"</strong>")
					i += j + 4
					text = i
					continue
				}
				break
			}
			if j := r.indexByte(s[i+1:], '*'); j > 0 && tight(s[i+1:i+1+j]) {
				emit(i, "<em>"+r.inline(s[i+1:i+1+j], depth+1, noLink)+"</em>")
				i += j + 2
				text = i
				continue
			}
		case '[':
			if noLink || depth >= maxDepth {
				break
			}
			if label, target, n, ok := links.at(i); ok {
				emit(i, `<a href="`+r.escape(target)+`" rel="`+linkRel+`">`+r.inline(label, depth+1, true)+"</a>")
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

// linkScan finds links in one line in linear time (5B fix round 2, N1):
// the next ']' and '[' are remembered as the scan moves right, so a line
// of unclosed brackets is not searched again for every '['; parentheses
// are matched once for the whole line, and the first byte a target may
// not hold is known for every position. Each '(' after a label is tried
// at most once, and a target that fails stops at its scheme.
type linkScan struct {
	r                *renderer
	s                string
	closeAt, openAt  int   // the next ']' and '[' at or after the last ask; len(s) when none
	match, forbidden []int // built on the first label with a '(' after it
}

// next is the index of the first c at or after pos, given cur, the answer
// for an earlier pos; len(s) when there is none. pos never decreases.
func (l *linkScan) next(pos int, c byte, cur *int) int {
	if *cur < pos {
		if j := l.r.indexByte(l.s[pos:], c); j >= 0 {
			*cur = pos + j
		} else {
			*cur = len(l.s)
		}
	}
	return *cur
}

// at parses "[label](target)" at s[i]: the label without brackets, the
// target, and the length consumed. ok is false when there is none there,
// the label is empty or holds a bracket, or the target is too long, not
// closed, holds a byte a target may not, or is not allowed
// (allowedTarget). Parentheses inside the target nest (fix round 1,
// finding 5), so "https://e.com/a_(b)" stays whole.
func (l *linkScan) at(i int) (label, target string, n int, ok bool) {
	end := l.next(i+1, ']', &l.closeAt)
	if end >= len(l.s) || end == i+1 || l.next(i+1, '[', &l.openAt) < end || end+1 >= len(l.s) || l.s[end+1] != '(' {
		return "", "", 0, false
	}
	open := end + 1
	l.build()
	close := l.match[open]
	if close < 0 || close-open-1 > maxTarget || l.forbidden[open+1] < close {
		return "", "", 0, false
	}
	target = l.s[open+1 : close]
	l.r.steps += len(target)
	if !allowedTarget(target) {
		return "", "", 0, false
	}
	return l.s[i+1 : end], target, close + 1 - i, true
}

// build matches every '(' with its ')' (-1 when unmatched) and finds, for
// every position, the first byte at or after it that a target may not
// hold (len(s) when none), each in one pass.
func (l *linkScan) build() {
	if l.match != nil {
		return
	}
	s := l.s
	l.r.steps += 2 * len(s)
	l.match = make([]int, len(s))
	l.forbidden = make([]int, len(s)+1)
	var stack []int
	for k := 0; k < len(s); k++ {
		l.match[k] = -1
		switch s[k] {
		case '(':
			stack = append(stack, k)
		case ')':
			if n := len(stack); n > 0 {
				l.match[stack[n-1]] = k
				stack = stack[:n-1]
			}
		}
	}
	l.forbidden[len(s)] = len(s)
	for k := len(s) - 1; k >= 0; k-- {
		l.forbidden[k] = l.forbidden[k+1]
		if b := s[k]; b <= ' ' || b == 0x7f || strings.IndexByte("\"'<>\\`", b) >= 0 || (b == 0xc2 && k+1 < len(s) && s[k+1] >= 0x80 && s[k+1] <= 0x9f) {
			l.forbidden[k] = k
		}
	}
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
