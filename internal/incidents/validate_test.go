package incidents

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// TestNormalizeInput (plan R5): the rules for what a person types.
func TestNormalizeInput(t *testing.T) {
	page, comp := uuid.New(), uuid.New()
	ok := Input{Title: " Website down ", Impact: ImpactOutage, Status: StatusInvestigating, Body: "We look\r\ninto it.\t", PageIDs: []uuid.UUID{page, page}, ComponentIDs: []uuid.UUID{comp}}
	got, err := normalizeInput(ok)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Website down" || got.Body != "We look\ninto it." || len(got.PageIDs) != 1 || len(got.ComponentIDs) != 1 {
		t.Fatalf("normalized %+v", got)
	}
	bad := []struct {
		name string
		edit func(*Input)
	}{
		{"no title", func(i *Input) { i.Title = "  " }},
		{"long title", func(i *Input) { i.Title = strings.Repeat("x", 101) }},
		{"title with line break", func(i *Input) { i.Title = "a\nb" }},
		{"title with direction mark", func(i *Input) { i.Title = "a\u202eb" }},
		{"no body", func(i *Input) { i.Body = " \n " }},
		{"long body", func(i *Input) { i.Body = strings.Repeat("x", 5001) }},
		{"body with control", func(i *Input) { i.Body = "a\x07b" }},
		{"body with zero width", func(i *Input) { i.Body = "a\u200bb" }},
		{"bad impact", func(i *Input) { i.Impact = "minor" }},
		{"bad status", func(i *Input) { i.Status = "fixed" }},
		{"no page", func(i *Input) { i.PageIDs = nil }},
		{"nil page", func(i *Input) { i.PageIDs = []uuid.UUID{uuid.Nil} }},
		{"too many pages", func(i *Input) { i.PageIDs = ids(51) }},
		{"too many components", func(i *Input) { i.ComponentIDs = ids(101) }},
		{"nil alert", func(i *Input) { n := uuid.Nil; i.AlertID = &n }},
	}
	for _, c := range bad {
		in := ok
		c.edit(&in)
		if _, err := normalizeInput(in); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: %v, want invalid input", c.name, err)
		}
	}
	if long, err := normalizeInput(Input{Title: strings.Repeat("ä", 100), Impact: ImpactDegraded, Status: StatusResolved,
		Body: strings.Repeat("ö", 5000), PageIDs: []uuid.UUID{page}}); err != nil || len([]rune(long.Body)) != 5000 {
		t.Fatalf("limits count characters: %v", err)
	}
}

// TestNormalizeFilter: the list's status filter.
func TestNormalizeFilter(t *testing.T) {
	for _, s := range []string{"", "open", "investigating", "resolved"} {
		if err := normalizeFilter(Filter{Status: s}); err != nil {
			t.Errorf("%q: %v", s, err)
		}
	}
	if err := normalizeFilter(Filter{Status: "closed"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("closed: %v", err)
	}
}

func ids(n int) []uuid.UUID {
	out := make([]uuid.UUID, n)
	for i := range out {
		out[i] = uuid.New()
	}
	return out
}
