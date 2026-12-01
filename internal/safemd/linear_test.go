package safemd

import (
	"strings"
	"testing"
)

// renderCounted renders src and answers the bytes the renderer inspected.
func renderCounted(src string) (string, int) {
	r := &renderer{}
	out := r.render(src)
	return out, r.steps
}

// stepsPerByte bounds the work per input byte: a linear renderer stays
// under it whatever the input, a quadratic one exceeds it at the sizes
// below.
const stepsPerByte = 40

// pathological are bodies built to make link, emphasis or code parsing
// rescan the rest of the line, by name, for a length n.
var pathological = map[string]func(n int) string{
	"unclosed links":        func(n int) string { return strings.Repeat("[a](", n/4) },
	"open parentheses":      func(n int) string { return "[x](" + strings.Repeat("(", n) },
	"nested parentheses":    func(n int) string { return strings.Repeat("[a](https://e.com/(x)", n/20) },
	"open brackets":         func(n int) string { return strings.Repeat("[", n) },
	"brackets then close":   func(n int) string { return strings.Repeat("[", n) + "]" },
	"labels without target": func(n int) string { return strings.Repeat("[a]", n/3) },
	"label then open":       func(n int) string { return strings.Repeat("[a]([", n/5) },
	"emphasis around links": func(n int) string { return strings.Repeat("*[a](", n/5) + "*" },
	"bold around links":     func(n int) string { return strings.Repeat("**[a](", n/6) + "**" },
	"unclosed code":         func(n int) string { return strings.Repeat("a`", n/2) },
	"unclosed bold":         func(n int) string { return strings.Repeat("**a ", n/4) },
	"unclosed italic":       func(n int) string { return strings.Repeat("*a ", n/3) },
	"spaced emphasis":       func(n int) string { return strings.Repeat("* a *", n/5) },
	"stars":                 func(n int) string { return strings.Repeat("*", n) },
	"long allowed target":   func(n int) string { return strings.Repeat("[a](https://e.com/"+strings.Repeat("b", 50), n/70) },
	"valid links":           func(n int) string { return strings.Repeat("[**a**](https://e.com/(b)) ", n/27) },
	"nested emphasis":       func(n int) string { return strings.Repeat("**a *b **c *d", n/14) },
	"quotes":                func(n int) string { return strings.Repeat(`"`, n) },
}

// TestRenderIsLinear (5B fix round 2 N1, fix round 3 R2-1): every
// pathological body costs at most stepsPerByte inspected bytes per input
// byte, at 4 000 and at 32 000 bytes, and eight times the input costs at
// most nine times the steps. It counts work, not time, so machine load
// cannot decide it.
func TestRenderIsLinear(t *testing.T) {
	for name, build := range pathological {
		small, large := build(4000), build(32000)
		_, a := renderCounted(small)
		_, b := renderCounted(large)
		for _, c := range []struct {
			in    string
			steps int
		}{{small, a}, {large, b}} {
			if c.steps > stepsPerByte*len(c.in) {
				t.Errorf("%s: %d steps for %d bytes", name, c.steps, len(c.in))
			}
		}
		if b > 9*a*len(large)/(8*len(small)) {
			t.Errorf("%s: %d steps for %d bytes, %d for %d: not linear", name, a, len(small), b, len(large))
		}
	}
}

// TestRenderCountedMatchesRender: the counting renderer is Render.
func TestRenderCountedMatchesRender(t *testing.T) {
	for _, in := range []string{"", "a **b** [c](https://e.com)\n- x", strings.Repeat("[a](", 100)} {
		if out, _ := renderCounted(in); out != Render(in) {
			t.Fatalf("%q: %q vs %q", in, out, Render(in))
		}
	}
}

// BenchmarkRenderUnclosedLinks is the re-review's worst body: 5 000
// characters of unclosed links.
func BenchmarkRenderUnclosedLinks(b *testing.B) {
	in := strings.Repeat("[a](", 1250)
	for b.Loop() {
		_ = Render(in)
	}
}
