package statuspages

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
)

func TestNormalizeAccent(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		ok       bool
	}{
		{"", "", true},
		{"  ", "", true},
		{"#1A7F5A", "#1a7f5a", true},
		{"1a7f5a", "#1a7f5a", true},
		{" #ffffff ", "#ffffff", true},
		{"#fff", "", false},
		{"red", "", false},
		{"#1a7f5g", "", false},
		{"#1a7f5a00", "", false},
		{"##1a7f5a", "", false},
	} {
		got, err := normalizeAccent(tc.in)
		if tc.ok && (err != nil || got != tc.want) {
			t.Errorf("normalizeAccent(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
		if !tc.ok && !errors.Is(err, ErrInvalidInput) {
			t.Errorf("normalizeAccent(%q) = %q, %v; want refusal", tc.in, got, err)
		}
	}
}

// TestContrastRatio pins the WCAG formula on known pairs.
func TestContrastRatio(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want float64
	}{
		{"#000000", "#ffffff", 21},
		{"#ffffff", "#ffffff", 1},
		{"#777777", "#ffffff", 4.48},
		{"#767676", "#ffffff", 4.54},
	} {
		if got := Contrast(tc.a, tc.b); math.Abs(got-tc.want) > 0.01 {
			t.Errorf("Contrast(%s, %s) = %.3f, want %.2f", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestTextOn(t *testing.T) {
	for _, tc := range []struct {
		accent string
		want   TextColour
	}{
		{"#000000", TextWhite},
		{"#1a3d8f", TextWhite},
		{"#ffffff", TextBlack},
		{"#ffd400", TextBlack},
		{"#17803f", TextWhite},
	} {
		if got := TextOn(tc.accent); got != tc.want {
			t.Errorf("TextOn(%s) = %s, want %s", tc.accent, got, tc.want)
		}
	}
}

// TestEveryColourHasReadableText pins plan R6: black or white reaches
// 4.5:1 on every colour (the two luminance ranges overlap), so the spec's
// refusal never fires; sampled on a grid of every third channel value.
func TestEveryColourHasReadableText(t *testing.T) {
	worst := 21.0
	for r := 0; r < 256; r += 3 {
		for g := 0; g < 256; g += 3 {
			for b := 0; b < 256; b += 3 {
				c := fmt.Sprintf("#%02x%02x%02x", r, g, b)
				text := "#000000"
				if TextOn(c) == TextWhite {
					text = "#ffffff"
				}
				if ratio := Contrast(c, text); ratio < worst {
					worst = ratio
				}
			}
		}
	}
	if worst < MinContrast {
		t.Fatalf("worst text contrast %.3f < %.1f", worst, MinContrast)
	}
}

func TestNormalizeLabels(t *testing.T) {
	got, err := normalizeLabels(Labels{
		EN: LabelSet{Outage: "  Major outage ", Banner: "All good"},
		DE: LabelSet{NoData: "Unbekannt"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.EN.Outage != "Major outage" || got.EN.Banner != "All good" || got.DE.NoData != "Unbekannt" || got.Count() != 3 {
		t.Fatalf("got %+v (count %d)", got, got.Count())
	}
	for name, in := range map[string]Labels{
		"too long":    {EN: LabelSet{Operational: strings.Repeat("x", 41)}},
		"control":     {DE: LabelSet{Degraded: "a\nb"}},
		"invisible":   {EN: LabelSet{Maintenance: "a\u202eb"}},
		"de too long": {DE: LabelSet{Banner: strings.Repeat("ä", 41)}},
	} {
		if _, err := normalizeLabels(in); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: %v, want refusal", name, err)
		}
	}
	if _, err := normalizeLabels(Labels{EN: LabelSet{Operational: strings.Repeat("ä", 40)}}); err != nil {
		t.Errorf("40 characters refused: %v", err)
	}
}

// TestLabelsResolve: an override wins, an empty one falls back to the
// language's default, and the banner reads "banner" only when the page is
// operational (plan R8).
func TestLabelsResolve(t *testing.T) {
	l := Labels{EN: LabelSet{Outage: "Down", Banner: "Fine"}, DE: LabelSet{}}
	if got := l.StateLabel("en", StateOutage); got != "Down" {
		t.Errorf("en outage = %q", got)
	}
	if got := l.StateLabel("en", StateDegraded); got != "Degraded performance" {
		t.Errorf("en degraded = %q", got)
	}
	if got := l.StateLabel("de", StateOutage); got != "Ausfall" {
		t.Errorf("de outage = %q", got)
	}
	if got := l.BannerLabel("en", StateOperational); got != "Fine" {
		t.Errorf("en banner = %q", got)
	}
	if got := l.BannerLabel("en", StateOutage); got != "Down" {
		t.Errorf("en outage banner = %q", got)
	}
	if got := l.BannerLabel("de", StateOperational); got != "Alle Systeme in Betrieb" {
		t.Errorf("de banner = %q", got)
	}
	if got := l.StateLabel("fr", StateOutage); got != "Down" {
		t.Errorf("unknown language = %q, want English", got)
	}
}

func TestLabelsJSONLeavesOutEmpties(t *testing.T) {
	raw, err := Labels{EN: LabelSet{Outage: "Down"}}.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"en":{"outage":"Down"}}` {
		t.Fatalf("got %s", raw)
	}
	var back Labels
	if err := back.UnmarshalJSON(raw); err != nil || back.EN.Outage != "Down" || back.Count() != 1 {
		t.Fatalf("round trip %+v %v", back, err)
	}
	if raw, _ := (Labels{}).MarshalJSON(); string(raw) != `{}` {
		t.Fatalf("empty = %s", raw)
	}
}
