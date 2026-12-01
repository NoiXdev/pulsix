package maintenance

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestNormalizeVisibility (plan 5A-3 R1, R3): a public window needs the
// maintenance reason, a title and at least one page; its text keeps line
// breaks; an internal one takes no public fields.
func TestNormalizeVisibility(t *testing.T) {
	now := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	start, end := now.Add(time.Hour), now.Add(3*time.Hour)
	p1, p2 := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	base := func(mod func(*Input)) Input {
		in := Input{Name: "db", TargetKind: TargetOrg, StartsAt: &start, EndsAt: &end}
		mod(&in)
		return in
	}
	w, err := normalize(base(func(in *Input) {}), now)
	if err != nil || w.Visibility != VisibilityInternal || w.PublicTitle != "" || len(w.Pages) != 0 {
		t.Fatalf("default = %+v, %v", w, err)
	}
	w, err = normalize(base(func(in *Input) {
		in.Visibility, in.PublicTitle, in.PublicText = VisibilityPublic, "  Database upgrade ", "Line one\r\nLine two\n\tindented"
		in.PageIDs = []uuid.UUID{p1, p2, p1}
	}), now)
	if err != nil {
		t.Fatal(err)
	}
	if w.Visibility != VisibilityPublic || w.PublicTitle != "Database upgrade" || w.PublicText != "Line one\nLine two\n\tindented" {
		t.Fatalf("public = %+v", w)
	}
	if len(w.Pages) != 2 || w.Pages[0].ID != p1 || w.Pages[1].ID != p2 {
		t.Fatalf("pages = %+v, want p1, p2 once each", w.Pages)
	}
	many := make([]uuid.UUID, 51)
	for i := range many {
		many[i] = uuid.Must(uuid.NewV7())
	}
	bad := map[string]func(*Input){
		"unknown visibility": func(in *Input) { in.Visibility = "secret" },
		"public silence": func(in *Input) {
			in.Visibility, in.Reason, in.PublicTitle, in.PageIDs = VisibilityPublic, ReasonSilence, "t", []uuid.UUID{p1}
		},
		"public without title":  func(in *Input) { in.Visibility, in.PageIDs = VisibilityPublic, []uuid.UUID{p1} },
		"public blank title":    func(in *Input) { in.Visibility, in.PublicTitle, in.PageIDs = VisibilityPublic, "   ", []uuid.UUID{p1} },
		"public without pages":  func(in *Input) { in.Visibility, in.PublicTitle = VisibilityPublic, "t" },
		"public too many pages": func(in *Input) { in.Visibility, in.PublicTitle, in.PageIDs = VisibilityPublic, "t", many },
		"public nil page": func(in *Input) {
			in.Visibility, in.PublicTitle, in.PageIDs = VisibilityPublic, "t", []uuid.UUID{uuid.Nil}
		},
		"long title": func(in *Input) {
			in.Visibility, in.PublicTitle, in.PageIDs = VisibilityPublic, strings.Repeat("x", 101), []uuid.UUID{p1}
		},
		"control in title": func(in *Input) { in.Visibility, in.PublicTitle, in.PageIDs = VisibilityPublic, "a\nb", []uuid.UUID{p1} },
		"format in title": func(in *Input) {
			in.Visibility, in.PublicTitle, in.PageIDs = VisibilityPublic, "a\u202eb", []uuid.UUID{p1}
		},
		"long text": func(in *Input) {
			in.Visibility, in.PublicTitle, in.PublicText, in.PageIDs = VisibilityPublic, "t", strings.Repeat("x", 2001), []uuid.UUID{p1}
		},
		"control in text": func(in *Input) {
			in.Visibility, in.PublicTitle, in.PublicText, in.PageIDs = VisibilityPublic, "t", "a\x07b", []uuid.UUID{p1}
		},
		"internal with title": func(in *Input) { in.Visibility, in.PublicTitle = VisibilityInternal, "t" },
		"internal with text":  func(in *Input) { in.Visibility, in.PublicText = VisibilityInternal, "t" },
		"internal with pages": func(in *Input) { in.Visibility, in.PageIDs = VisibilityInternal, []uuid.UUID{p1} },
		"unset with title":    func(in *Input) { in.PublicTitle = "t" },
		"unset with pages":    func(in *Input) { in.PageIDs = []uuid.UUID{p1} },
	}
	for name, mod := range bad {
		if _, err := normalize(base(mod), now); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: err = %v, want ErrInvalidInput", name, err)
		}
	}
	// 2000 characters, not bytes.
	if _, err := normalize(base(func(in *Input) {
		in.Visibility, in.PublicTitle, in.PublicText, in.PageIDs = VisibilityPublic, strings.Repeat("ä", 100), strings.Repeat("ü", 2000), []uuid.UUID{p1}
	}), now); err != nil {
		t.Fatalf("limits count characters: %v", err)
	}
}
