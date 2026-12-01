package incidents

import (
	"testing"
	"time"
)

func upd(s Status, minute int) Update {
	return Update{Status: s, CreatedAt: time.Date(2026, 12, 1, 10, minute, 0, 0, time.UTC)}
}

// TestOpenSpans (plan R11): open from the first update to the resolving
// one, again from a reopening update; still open has no end.
func TestOpenSpans(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2026, 12, 1, 10, m, 0, 0, time.UTC) }
	cases := []struct {
		name string
		in   []Update
		want []Span
	}{
		{"none", nil, nil},
		{"open", []Update{upd(StatusInvestigating, 0), upd(StatusIdentified, 5)}, []Span{{Start: at(0)}}},
		{"resolved", []Update{upd(StatusInvestigating, 0), upd(StatusResolved, 10)}, []Span{{Start: at(0), End: at(10)}}},
		{"reopened", []Update{upd(StatusInvestigating, 0), upd(StatusResolved, 10), upd(StatusResolved, 11), upd(StatusMonitoring, 20)},
			[]Span{{Start: at(0), End: at(10)}, {Start: at(20)}}},
		{"created resolved", []Update{upd(StatusResolved, 0)}, nil},
	}
	for _, c := range cases {
		got := OpenSpans(c.in)
		if len(got) != len(c.want) {
			t.Fatalf("%s: %v, want %v", c.name, got, c.want)
		}
		for i := range got {
			if !got[i].Start.Equal(c.want[i].Start) || !got[i].End.Equal(c.want[i].End) {
				t.Fatalf("%s: %v, want %v", c.name, got, c.want)
			}
		}
	}
}

// TestStatusOf (plan R3): the newest update's status; resolved carries
// its time.
func TestStatusOf(t *testing.T) {
	if s, at := statusOf([]Update{upd(StatusInvestigating, 0), upd(StatusResolved, 9)}); s != StatusResolved || at == nil || at.Minute() != 9 {
		t.Fatalf("resolved: %s %v", s, at)
	}
	if s, at := statusOf([]Update{upd(StatusResolved, 0), upd(StatusMonitoring, 9)}); s != StatusMonitoring || at != nil {
		t.Fatalf("reopened: %s %v", s, at)
	}
}
