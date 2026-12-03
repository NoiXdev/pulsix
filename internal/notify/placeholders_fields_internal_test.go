package notify

import (
	"sort"
	"strings"
	"testing"
)

// TestEveryPlaceholderResolvesForSomeEvent: each documented placeholder
// resolves, to a value, for at least one event kind's sample, so none of
// them is dead; and on an event that carries no section only the event's
// own and the organization's fields resolve.
func TestEveryPlaceholderResolvesForSomeEvent(t *testing.T) {
	samples := append(validationSamples(), sampleRunOrigins()...)
	for _, kind := range sampleEventKinds() {
		samples = append(samples, sampleEventForKind(kind))
	}
	var dead []string
	for name, field := range placeholderFields {
		resolved := false
		for _, ev := range samples {
			if v, ok := field(ev); ok && v != nil {
				resolved = true
				break
			}
		}
		if !resolved {
			dead = append(dead, name)
		}
	}
	sort.Strings(dead)
	if len(dead) > 0 {
		t.Fatalf("placeholders no sample event resolves: %v", dead)
	}

	for name, field := range placeholderFields {
		_, ok := field(Event{Kind: EventRunFinished})
		own := strings.HasPrefix(name, "event.kind") || strings.HasPrefix(name, "event.at") || strings.HasPrefix(name, "org.")
		if ok != own {
			t.Errorf("%s on an event without sections: ok = %v, want %v", name, ok, own)
		}
	}
}
