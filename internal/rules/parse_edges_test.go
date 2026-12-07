package rules_test

import (
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/rules"
)

// TestParseNamesTheTokenItDidNotExpect: a refusal names the token it met
// by its own spelling, for every operator and for an identifier, and
// refusals deep in an or, an and, a sum or a product come through.
func TestParseNamesTheTokenItDidNotExpect(t *testing.T) {
	for src, want := range map[string]string{
		`cpu.used_pct > 1 or`:                 "expected expression, got end of input",
		`cpu.used_pct > 1 and`:                "expected expression, got end of input",
		`cpu.used_pct + < 1`:                  "expected expression, got '<'",
		`cpu.used_pct * <= 1`:                 "expected expression, got '<='",
		`cpu.used_pct > (1 cpu.used_pct)`:     `expected ')', got identifier "cpu.used_pct"`,
		`avg(cpu.used_pct, -) > 1`:            "expected a duration, got '-'",
		`avg(cpu.used_pct, *) > 1`:            "expected a duration, got '*'",
		`avg(cpu.used_pct, /) > 1`:            "expected a duration, got '/'",
		`avg(cpu.used_pct, >=) > 1`:           "expected a duration, got '>='",
		`avg(cpu.used_pct, ==) > 1`:           "expected a duration, got '=='",
		`avg(cpu.used_pct, !=) > 1`:           "expected a duration, got '!='",
		`avg(cpu.used_pct, cpu.used_pct) > 1`: `expected a duration, got identifier "cpu.used_pct"`,
		`cpu.used_pct > 1 #`:                  `unexpected character "#"`,
	} {
		_, err := rules.Parse(src)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Parse(%q) = %v, want an error containing %q", src, err, want)
		}
	}
}

// TestParseAcceptsNotEqual: != compares like the other operators.
func TestParseAcceptsNotEqual(t *testing.T) {
	n, err := rules.Parse(`cpu.used_pct != 1`)
	if err != nil {
		t.Fatal(err)
	}
	if n.Op != "!=" {
		t.Fatalf("op = %q, want !=", n.Op)
	}
}
