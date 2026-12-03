package statuspages

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
)

// TestShortHashKeepsAShortHashWhole: the public URL carries a hash's first
// 16 characters, and a shorter one as it is.
func TestShortHashKeepsAShortHashWhole(t *testing.T) {
	for in, want := range map[string]string{
		"":                       "",
		"abc":                    "abc",
		"0123456789abcdef":       "0123456789abcdef",
		"0123456789abcdef012345": "0123456789abcdef",
	} {
		if got := ShortHash(in); got != want {
			t.Errorf("ShortHash(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestLabelSetStateNamesEachState: each state reads its own override; a
// state the set has no field for reads nothing.
func TestLabelSetStateNamesEachState(t *testing.T) {
	s := LabelSet{Operational: "up", Degraded: "slow", Outage: "down", Maintenance: "work", NoData: "quiet", Banner: "all good"}
	for st, want := range map[State]string{
		StateOperational: "up", StateDegraded: "slow", StateOutage: "down",
		StateMaintenance: "work", StateNoData: "quiet", State("bogus"): "",
	} {
		if got := s.state(st); got != want {
			t.Errorf("state(%q) = %q, want %q", st, got, want)
		}
	}
}

// TestLuminanceOfAMalformedColourIsBlack: a colour that is not #rrggbb
// reads as black, the darkest case, rather than failing.
func TestLuminanceOfAMalformedColourIsBlack(t *testing.T) {
	for _, c := range []string{"#zzzzzz", "#fff", "#1234567", ""} {
		if got := luminance(c); got != 0 {
			t.Errorf("luminance(%q) = %v, want 0", c, got)
		}
	}
	if got := luminance("#ffffff"); got != 1 {
		t.Fatalf("luminance(white) = %v, want 1", got)
	}
}

// TestLabelsUnmarshalRefusesAnotherShape: labels that are not an object
// by language are refused, and the value is left as it was.
func TestLabelsUnmarshalRefusesAnotherShape(t *testing.T) {
	l := Labels{EN: LabelSet{Banner: "kept"}}
	if err := json.Unmarshal([]byte(`["en"]`), &l); err == nil {
		t.Fatal("an array was read as labels")
	}
	if l.EN.Banner != "kept" {
		t.Fatalf("labels changed to %+v", l)
	}
}

// TestCheckJPEGMarkersFraming: the marker walk passes fill bytes, stuffed
// bytes and restart markers, stops at a segment cut short or at the end of
// the data, and refuses a file of more segments than it will walk.
func TestCheckJPEGMarkersFraming(t *testing.T) {
	soi := []byte{0xff, 0xd8}
	seg := []byte{0xff, 0xe0, 0x00, 0x02} // an empty APP0 segment
	join := func(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
	ok := map[string][]byte{
		"fill bytes before a marker":    join(soi, []byte{0xff, 0xff, 0xff}, seg, []byte{0xff, 0xd9}),
		"stuffed byte and restart":      join(soi, []byte{0xff, 0x00, 0xff, 0xd0, 0x12}, seg, []byte{0xff, 0xd9}),
		"a segment cut short":           join(soi, []byte{0xff, 0xe0, 0x00}),
		"data ending without EOI":       join(soi, seg, []byte{0x01, 0x02}),
		"as many segments as it allows": join(soi, bytes.Repeat(seg, maxJPEGSegments), []byte{0xff, 0xd9}),
	}
	for name, raw := range ok {
		if err := checkJPEGMarkers(raw); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	tooMany := join(soi, bytes.Repeat(seg, maxJPEGSegments+1), []byte{0xff, 0xd9})
	if err := checkJPEGMarkers(tooMany); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("too many segments: %v, want ErrInvalidInput", err)
	}
}
