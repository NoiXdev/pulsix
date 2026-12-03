package snmp

import (
	"math"
	"testing"

	"github.com/gosnmp/gosnmp"
)

// TestAnswersRefusesAMismatchedAnswer: an answer that is missing, has a
// variable too few, or names another OID is malformed for every OID asked.
func TestAnswersRefusesAMismatchedAnswer(t *testing.T) {
	oids := []string{".1.3.6.1.2.1.1.3.0", ".1.3.6.1.2.1.1.5.0"}
	tests := []struct {
		name string
		pkt  *gosnmp.SnmpPacket
		want string
	}{
		{"no packet", nil, errMalformed},
		{"error status", &gosnmp.SnmpPacket{Error: gosnmp.GenErr}, "the device answered with error GenErr"},
		{"one variable short", &gosnmp.SnmpPacket{Variables: []gosnmp.SnmpPDU{{Name: oids[0]}}}, errMalformed},
		{"another OID", &gosnmp.SnmpPacket{Variables: []gosnmp.SnmpPDU{{Name: oids[0]}, {Name: ".1.3.6.1.2.1.1.6.0"}}}, errMalformed},
		// gosnmp may drop the leading dot: the same OID still matches.
		{"without the leading dot", &gosnmp.SnmpPacket{Variables: []gosnmp.SnmpPDU{{Name: "1.3.6.1.2.1.1.3.0"}, {Name: oids[1]}}}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			vars, got := answers(tc.pkt, oids)
			if got != tc.want || (tc.want == "") != (vars != nil) {
				t.Fatalf("answers = %v, %q; want %q", vars, got, tc.want)
			}
		})
	}
}

// TestNumberReadersTakeEveryDecodedType: each Go type gosnmp decodes a
// number into reads as that number with its exact spelling, and the
// narrower readers refuse what they cannot hold.
func TestNumberReadersTakeEveryDecodedType(t *testing.T) {
	for _, tc := range []struct {
		in      any
		num     float64
		spelled string
	}{
		{int(-3), -3, "-3"},
		{int32(-7), -7, "-7"},
		{int64(1) << 60, 1 << 60, "1152921504606846976"},
		{uint(9), 9, "9"},
		{uint32(4000000000), 4000000000, "4000000000"},
		{uint64(18446744073709551615), 18446744073709551615, "18446744073709551615"},
		{float32(0.15), 0.15, "0.15"},
		{math.Copysign(0, -1), 0, "0"},
	} {
		f, ok := toFloat(tc.in)
		if !ok || f != tc.num || spell(tc.in, f) != tc.spelled {
			t.Fatalf("%T(%v) = %v %v, %q; want %v, %q", tc.in, tc.in, f, ok, spell(tc.in, f), tc.num, tc.spelled)
		}
	}
	if _, ok := toFloat("12"); ok {
		t.Fatal("a string read as a number")
	}

	for _, tc := range []struct {
		in   any
		want uint64
		ok   bool
	}{{uint(1), 1, true}, {uint32(2), 2, true}, {uint64(3), 3, true}, {int(4), 4, true}, {int(-1), 0, false}, {int32(5), 0, false}} {
		if got, ok := toUint(tc.in); got != tc.want || ok != tc.ok {
			t.Fatalf("toUint(%T %v) = %d, %v; want %d, %v", tc.in, tc.in, got, ok, tc.want, tc.ok)
		}
	}
	for _, tc := range []struct {
		in   any
		want int64
		ok   bool
	}{{int(-1), -1, true}, {int32(-2), -2, true}, {int64(-3), -3, true}, {uint(4), 0, false}} {
		if got, ok := toInt(tc.in); got != tc.want || ok != tc.ok {
			t.Fatalf("toInt(%T %v) = %d, %v; want %d, %v", tc.in, tc.in, got, ok, tc.want, tc.ok)
		}
	}
	if s, ok := toText("1.3.6.1"); !ok || s != "1.3.6.1" {
		t.Fatalf("toText(string) = %q, %v", s, ok)
	}
	if _, ok := toText(42); ok {
		t.Fatal("a number read as text")
	}
}
