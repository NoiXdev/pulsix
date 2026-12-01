package safemd

import (
	"strings"
	"testing"
	"time"
)

// renderTime is the fastest of a few renders of in.
func renderTime(in string) time.Duration {
	best := time.Duration(1 << 62)
	for range 5 {
		start := time.Now()
		_ = Render(in)
		best = min(best, time.Since(start))
	}
	return best
}

// TestRenderIsLinear (5B fix round 2, N1): bodies built to make link,
// emphasis or code parsing rescan the rest of the line render in linear
// time. Eight times the input may take at most 24 times as long (linear
// is 8, quadratic 64), measured on the fastest of five runs so a slow
// moment does not decide.
func TestRenderIsLinear(t *testing.T) {
	if testing.Short() {
		t.Skip("timing")
	}
	patterns := map[string]func(n int) string{
		"unclosed links":        func(n int) string { return strings.Repeat("[a](", n/4) },
		"open parentheses":      func(n int) string { return "[x](" + strings.Repeat("(", n) },
		"nested parentheses":    func(n int) string { return strings.Repeat("[a](https://e.com/(x)", n/20) },
		"open brackets":         func(n int) string { return strings.Repeat("[", n) },
		"brackets then close":   func(n int) string { return strings.Repeat("[", n) + "]" },
		"labels without target": func(n int) string { return strings.Repeat("[a]", n/3) },
		"unclosed code":         func(n int) string { return strings.Repeat("a`", n/2) },
		"unclosed bold":         func(n int) string { return strings.Repeat("**a ", n/4) },
		"unclosed italic":       func(n int) string { return strings.Repeat("*a ", n/3) },
		"spaced emphasis":       func(n int) string { return strings.Repeat("* a *", n/5) },
		"long allowed target":   func(n int) string { return strings.Repeat("[a](https://e.com/"+strings.Repeat("b", 50), n/70) },
	}
	const small, large = 4000, 32000
	for name, build := range patterns {
		a, b := renderTime(build(small)), renderTime(build(large))
		if a < 20*time.Microsecond {
			a = 20 * time.Microsecond // below the clock's resolution
		}
		if ratio := float64(b) / float64(a); ratio > 24 {
			t.Errorf("%s: %v for %d bytes, %v for %d (%.0fx): not linear", name, a, small, b, large, ratio)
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
