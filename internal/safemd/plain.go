package safemd

import (
	"html"
	"regexp"
	"strings"
)

// blankRuns are three or more line breaks, which Plain folds to one blank
// line.
var blankRuns = regexp.MustCompile(`\n{3,}`)

// Plain renders src as plain text for e-mail (status page subscriptions,
// plan 5C-3 R13): what Render shows, without markup. List items start with
// "- ", a link reads "label (target)" (just the label when it is the target
// or a mailto address), blocks are a blank line apart, and everything
// Render escapes reads as it was typed.
func Plain(src string) string {
	out := Render(src)
	var b, label strings.Builder
	href, inLink := "", false
	text := func(s string) {
		s = html.UnescapeString(s)
		if inLink {
			label.WriteString(s)
			return
		}
		b.WriteString(s)
	}
	for i := 0; i < len(out); {
		switch out[i] {
		case '\n':
			b.WriteString("\n\n")
			i++
			continue
		case '<':
			j := strings.IndexByte(out[i:], '>')
			if j < 0 {
				text(out[i:])
				i = len(out)
				continue
			}
			tag := out[i+1 : i+j]
			i += j + 1
			switch {
			case tag == "br", tag == "/li":
				b.WriteString("\n")
			case tag == "li":
				b.WriteString("- ")
			case strings.HasPrefix(tag, `a href="`):
				v := strings.TrimPrefix(tag, `a href="`)
				if k := strings.IndexByte(v, '"'); k >= 0 {
					v = v[:k]
				}
				href, inLink = html.UnescapeString(v), true
				label.Reset()
			case tag == "/a":
				inLink = false
				l := label.String()
				b.WriteString(l)
				if l != href && "mailto:"+l != href {
					b.WriteString(" (" + href + ")")
				}
			}
			continue
		}
		j := strings.IndexAny(out[i:], "<\n")
		if j < 0 {
			j = len(out) - i
		}
		text(out[i : i+j])
		i += j
	}
	return strings.TrimSpace(blankRuns.ReplaceAllString(b.String(), "\n\n"))
}
