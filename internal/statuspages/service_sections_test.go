package statuspages_test

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/statuspages"
)

// TestSQLSectionEdits: a page's sections are listed in order and renamed;
// a page holds at most MaxSectionsPerPage of them; deleting or reordering
// with an id that is not the page's is refused.
func TestSQLSectionEdits(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "section-edits")
	p := w.page(t, "section-edits")

	if _, err := w.svc.ListSections(w.ctx, w.org, uuid.Must(uuid.NewV7())); !errors.Is(err, statuspages.ErrNotFound) {
		t.Fatalf("ListSections(unknown page) = %v, want ErrNotFound", err)
	}
	ids := make([]uuid.UUID, 0, statuspages.MaxSectionsPerPage)
	for i := range statuspages.MaxSectionsPerPage {
		s, err := w.svc.CreateSection(w.ctx, w.org, p.ID, "Section "+string(rune('A'+i)))
		if err != nil {
			t.Fatalf("section %d: %v", i, err)
		}
		ids = append(ids, s.ID)
	}
	if _, err := w.svc.CreateSection(w.ctx, w.org, p.ID, "One too many"); !errors.Is(err, statuspages.ErrInvalidInput) {
		t.Fatalf("CreateSection(over the limit) = %v, want ErrInvalidInput", err)
	}

	renamed, err := w.svc.UpdateSection(w.ctx, w.org, p.ID, ids[0], "  Web shop  ")
	if err != nil || renamed.Title != "Web shop" {
		t.Fatalf("UpdateSection() = %+v, %v; want the trimmed title", renamed, err)
	}
	if _, err := w.svc.UpdateSection(w.ctx, w.org, p.ID, ids[0], "   "); !errors.Is(err, statuspages.ErrInvalidInput) {
		t.Fatalf("UpdateSection(blank) = %v, want ErrInvalidInput", err)
	}
	list, err := w.svc.ListSections(w.ctx, w.org, p.ID)
	if err != nil || len(list) != statuspages.MaxSectionsPerPage || list[0].Title != "Web shop" || list[1].ID != ids[1] {
		t.Fatalf("ListSections() = %d sections (first %q), %v", len(list), list[0].Title, err)
	}

	if _, err := w.svc.DeleteSection(w.ctx, w.org, p.ID, uuid.Must(uuid.NewV7())); !errors.Is(err, statuspages.ErrNotFound) {
		t.Fatalf("DeleteSection(unknown) = %v, want ErrNotFound", err)
	}
	if _, err := w.svc.ReorderSections(w.ctx, w.org, p.ID, ids[1:]); !errors.Is(err, statuspages.ErrConflict) {
		t.Fatalf("ReorderSections(missing one) = %v, want ErrConflict", err)
	}
}

// TestServiceOptionsAndEntropy: the clock and entropy options are used,
// and a service whose entropy runs dry panics instead of inventing an id.
func TestServiceOptionsAndEntropy(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "service-options")
	addr := statuspages.Addresses{BaseURL: "https://status.example.test"}
	seed := bytes.Repeat([]byte{7}, 16) // exactly one id
	svc := statuspages.NewService(w.store, nil, addr, statuspages.WithClock(func() time.Time { return time.Unix(0, 0) }), statuspages.WithRand(bytes.NewReader(seed)))
	if svc.Addresses() != addr {
		t.Fatalf("Addresses() = %+v, want %+v", svc.Addresses(), addr)
	}
	p, err := svc.CreatePage(w.ctx, w.org, statuspages.PageInput{Name: "Seeded", Slug: "seeded"})
	if err != nil {
		t.Fatal(err)
	}
	if p.ID.Version() != 7 {
		t.Fatalf("page id %s is not a version 7 id", p.ID)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("CreateSection with no entropy left did not panic")
		}
	}()
	_, _ = svc.CreateSection(w.ctx, w.org, p.ID, "Drained")
}
