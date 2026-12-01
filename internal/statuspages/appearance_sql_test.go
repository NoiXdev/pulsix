package statuspages_test

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"testing"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/statuspages"
)

func pngOf(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestSQLAppearance (plan 5C-1 R11): the theme is written apart from the
// general settings, survives a general update, and reaches the public
// read model.
func TestSQLAppearance(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "org-appear")
	p, err := w.svc.CreatePage(w.ctx, w.org, statuspages.PageInput{Name: "Shop", Slug: "shop-appear"})
	if err != nil {
		t.Fatal(err)
	}
	after, before, err := w.svc.UpdateAppearance(w.ctx, w.org, p.ID, statuspages.Appearance{
		AccentColor: "#1A7F5A", Indexable: true, Labels: statuspages.Labels{EN: statuspages.LabelSet{Outage: " Down "}, DE: statuspages.LabelSet{Banner: "Alles gut"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if before.AccentColor != "" || after.AccentColor != "#1a7f5a" || !after.Indexable || after.Labels.EN.Outage != "Down" || after.Labels.DE.Banner != "Alles gut" {
		t.Fatalf("before %+v after %+v", before, after)
	}
	if !after.UpdatedAt.After(before.UpdatedAt) && !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatal("updated_at went back")
	}
	// A general update keeps the theme.
	if _, _, err := w.svc.UpdatePage(w.ctx, w.org, p.ID, statuspages.PageInput{Name: "Shop", Slug: "shop-appear", Published: true}); err != nil {
		t.Fatal(err)
	}
	got, err := w.svc.GetPage(w.ctx, w.org, p.ID)
	if err != nil || got.AccentColor != "#1a7f5a" || got.Labels.Count() != 2 || !got.Indexable {
		t.Fatalf("after a general update: %+v %v", got, err)
	}
	pub, err := w.svc.PublicPage(bg, "shop-appear")
	if err != nil {
		t.Fatal(err)
	}
	if pub.AccentColor != "#1a7f5a" || !pub.Indexable || pub.Labels.EN.Outage != "Down" || pub.LogoHash != "" {
		t.Fatalf("public %+v", pub)
	}
	for name, in := range map[string]statuspages.Appearance{
		"colour": {AccentColor: "teal"},
		"label":  {Labels: statuspages.Labels{EN: statuspages.LabelSet{NoData: "0123456789012345678901234567890123456789x"}}},
	} {
		if _, _, err := w.svc.UpdateAppearance(w.ctx, w.org, p.ID, in); !errors.Is(err, statuspages.ErrInvalidInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
	other := newWorld(t, w.d, "org-appear-other")
	if _, _, err := other.svc.UpdateAppearance(other.ctx, other.org, p.ID, statuspages.Appearance{}); !errors.Is(err, statuspages.ErrNotFound) {
		t.Fatalf("another organization's page: %v", err)
	}
}

// TestSQLLogo (plan 5C-1 R2-R5): a stored logo is the re-encoded PNG, the
// page carries its hash, the public read finds it only on a published
// page, and removing it clears both.
func TestSQLLogo(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "org-logo")
	p, err := w.svc.CreatePage(w.ctx, w.org, statuspages.PageInput{Name: "Shop", Slug: "shop-logo"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Logo(w.ctx, w.org, p.ID); !errors.Is(err, statuspages.ErrNotFound) {
		t.Fatalf("no logo yet: %v", err)
	}
	if _, _, err := w.svc.SetLogo(w.ctx, w.org, p.ID, []byte("GIF89a")); !errors.Is(err, statuspages.ErrInvalidInput) {
		t.Fatalf("a GIF: %v", err)
	}
	page, logo, err := w.svc.SetLogo(w.ctx, w.org, p.ID, pngOf(t, 30, 10))
	if err != nil {
		t.Fatal(err)
	}
	if page.LogoHash != logo.SHA256 || logo.Width != 30 || logo.Height != 10 {
		t.Fatalf("page %+v logo %dx%d", page, logo.Width, logo.Height)
	}
	stored, err := w.svc.Logo(w.ctx, w.org, p.ID)
	if err != nil || !bytes.Equal(stored.PNG, logo.PNG) {
		t.Fatalf("stored logo differs: %v", err)
	}
	other := newWorld(t, w.d, "org-logo-other")
	if _, _, err := other.svc.SetLogo(other.ctx, other.org, p.ID, pngOf(t, 5, 5)); !errors.Is(err, statuspages.ErrNotFound) {
		t.Fatalf("another organization's page: %v", err)
	}
	if _, err := other.svc.Logo(other.ctx, other.org, p.ID); !errors.Is(err, statuspages.ErrNotFound) {
		t.Fatalf("another organization reads the logo: %v", err)
	}
	if _, err := w.svc.PublicLogo(bg, "shop-logo"); !errors.Is(err, statuspages.ErrNotFound) {
		t.Fatalf("unpublished page served its logo: %v", err)
	}
	if _, _, err := w.svc.UpdatePage(w.ctx, w.org, p.ID, statuspages.PageInput{Name: "Shop", Slug: "shop-logo", Published: true}); err != nil {
		t.Fatal(err)
	}
	pub, err := w.svc.PublicLogo(bg, "shop-logo")
	if err != nil || !bytes.Equal(pub, logo.PNG) {
		t.Fatalf("public logo: %v", err)
	}
	if pp, err := w.svc.PublicPage(bg, "shop-logo"); err != nil || pp.LogoHash != logo.SHA256 {
		t.Fatalf("public page hash %q %v", pp.LogoHash, err)
	}
	// A second upload replaces the first.
	_, second, err := w.svc.SetLogo(w.ctx, w.org, p.ID, pngOf(t, 12, 12))
	if err != nil || second.SHA256 == logo.SHA256 {
		t.Fatalf("replace: %v", err)
	}
	page, err = w.svc.RemoveLogo(w.ctx, w.org, p.ID)
	if err != nil || page.LogoHash != "" {
		t.Fatalf("remove: %+v %v", page, err)
	}
	if _, err := w.svc.RemoveLogo(w.ctx, w.org, p.ID); !errors.Is(err, statuspages.ErrNotFound) {
		t.Fatalf("remove twice: %v", err)
	}
	if _, err := w.svc.PublicLogo(bg, "shop-logo"); !errors.Is(err, statuspages.ErrNotFound) {
		t.Fatalf("removed logo still served: %v", err)
	}
	if _, err := w.svc.PublicLogo(bg, "Not A Slug"); !errors.Is(err, statuspages.ErrNotFound) {
		t.Fatalf("malformed slug: %v", err)
	}
}
