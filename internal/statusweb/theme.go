package statusweb

import (
	"html/template"
	"regexp"

	"github.com/noixdev/pulsix/internal/statuspages"
)

// The card colours of the stylesheet's light and dark palettes, which
// links in incident text sit on (TestCardColoursMatchTheStylesheet).
const (
	lightCard = "#ffffff"
	darkCard  = "#171b23"
)

var hexColour = regexp.MustCompile(`^#[0-9a-f]{6}$`)

// themeCSS is the stylesheet a page's accent colour adds (plan 5C-1 R7):
// the header band in the accent with black or white text, and links in
// incident text in the accent in each colour scheme where it reads at
// 4.5:1 on the card, the default link colour where it does not. Without
// a valid accent there is no band and nothing is added.
func themeCSS(accent string) (template.CSS, bool) {
	if !hexColour.MatchString(accent) {
		return "", false
	}
	text := "#ffffff"
	if statuspages.TextOn(accent) == statuspages.TextBlack {
		text = "#000000"
	}
	css := ".band{background:" + accent + ";color:" + text + "}"
	link := func(card string) string {
		if statuspages.Contrast(accent, card) >= statuspages.MinContrast {
			return ".md a{color:" + accent + "}"
		}
		return ".md a{color:var(--blue)}"
	}
	css += link(lightCard) + "@media (prefers-color-scheme:dark){" + link(darkCard) + "}"
	//nolint:gosec // built from a #rrggbb checked above and fixed text only
	return template.CSS(css), true
}
