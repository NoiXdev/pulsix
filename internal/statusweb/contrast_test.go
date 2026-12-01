package statusweb

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// palettes reads the light and the dark :root custom properties of the
// page's stylesheet.
func palettes(t *testing.T) (light, dark map[string]string) {
	t.Helper()
	raw, err := assets.ReadFile("assets/layout.html")
	if err != nil {
		t.Fatal(err)
	}
	blocks := regexp.MustCompile(`:root\{([^}]*)\}`).FindAllStringSubmatch(string(raw), -1)
	if len(blocks) != 2 {
		t.Fatalf("%d :root blocks, want light and dark", len(blocks))
	}
	parse := func(body string) map[string]string {
		out := map[string]string{}
		for _, decl := range strings.Split(body, ";") {
			if k, v, ok := strings.Cut(decl, ":"); ok {
				out[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
		return out
	}
	light, dark = parse(blocks[0][1]), parse(blocks[1][1])
	for k, v := range light {
		if _, ok := dark[k]; !ok {
			dark[k] = v
		}
	}
	return light, dark
}

// luminance is a #rrggbb colour's relative luminance (WCAG 2).
func luminance(t *testing.T, hex string) float64 {
	t.Helper()
	if len(hex) != 7 || hex[0] != '#' {
		t.Fatalf("colour %q is not #rrggbb", hex)
	}
	var l float64
	for i, w := range []float64{0.2126, 0.7152, 0.0722} {
		v, err := strconv.ParseUint(hex[1+2*i:3+2*i], 16, 8)
		if err != nil {
			t.Fatal(err)
		}
		c := float64(v) / 255
		if c <= 0.03928 {
			c /= 12.92
		} else {
			c = math.Pow((c+0.055)/1.055, 2.4)
		}
		l += w * c
	}
	return l
}

func contrast(t *testing.T, a, b string) float64 {
	la, lb := luminance(t, a), luminance(t, b)
	return (math.Max(la, lb) + 0.05) / (math.Min(la, lb) + 0.05)
}

// TestContrast (fix round 1, finding 8): in light and dark mode, the
// banner's text reads at 4.5:1 on every banner colour, and every badge's
// text at 4.5:1 on the card.
func TestContrast(t *testing.T) {
	light, dark := palettes(t)
	for name, p := range map[string]map[string]string{"light": light, "dark": dark} {
		banner := map[string][2]string{
			"operational": {p["--banner-text"], p["--green"]}, "outage": {p["--banner-text"], p["--red"]},
			"maintenance": {p["--banner-text"], p["--blue"]}, "degraded": {"#1b1f27", p["--amber"]},
			"no_data": {p["--text"], p["--grey"]},
		}
		for state, pair := range banner {
			if r := contrast(t, pair[0], pair[1]); r < 4.5 {
				t.Errorf("%s banner %s: %s on %s is %.2f:1", name, state, pair[0], pair[1], r)
			}
		}
		for _, v := range []string{"--green", "--amber-text", "--red", "--blue", "--muted"} {
			if r := contrast(t, p[v], p["--card"]); r < 4.5 {
				t.Errorf("%s badge %s: %s on the card is %.2f:1", name, v, p[v], r)
			}
		}
	}
}
