package selector_test

import (
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/hosts/selector"
)

// TestSelectorMatchesHostKind is backlog 3.59: host.kind names the host's
// kind with every operator the grammar has for a tag value, alone and
// mixed with tag conditions.
func TestSelectorMatchesHostKind(t *testing.T) {
	tags := map[string]string{"role": "db"}
	cases := []struct {
		expr string
		kind string
		want bool
	}{
		{`host.kind = client`, "client", true},
		{`host.kind = client`, "server", false},
		{`host.kind=server`, "server", true},
		{`host.kind != client`, "server", true},
		{`host.kind != client`, "client", false},
		{`host.kind in (server, client)`, "client", true},
		{`host.kind in (server)`, "client", false},
		{`role = db and host.kind = server`, "server", true},
		{`role = db AND host.kind = server`, "client", false},
		{`role = web and host.kind = server`, "server", false},
		{`host.kind = "client"`, "client", true},
	}
	for _, c := range cases {
		sel, err := selector.Parse(c.expr)
		if err != nil {
			t.Fatalf("%s: %v", c.expr, err)
		}
		if got := sel.Matches(c.kind, tags); got != c.want {
			t.Errorf("%s on a %s: matches = %v, want %v", c.expr, c.kind, got, c.want)
		}
	}
}

// TestSelectorHostKindIsNotTheKindTag pins the owner's ruling: kind=client
// keeps meaning a tag named kind, and host.kind never reads that tag.
func TestSelectorHostKindIsNotTheKindTag(t *testing.T) {
	tagged := map[string]string{"kind": "client", "host.kind": "client"}
	tag, err := selector.Parse(`kind = client`)
	if err != nil {
		t.Fatal(err)
	}
	if !tag.Matches("server", tagged) || tag.Matches("client", map[string]string{}) {
		t.Fatal("kind = client does not read the tag kind")
	}
	field, err := selector.Parse(`host.kind = client`)
	if err != nil {
		t.Fatal(err)
	}
	if field.Matches("server", tagged) {
		t.Fatal("host.kind = client read a tag instead of the host's kind")
	}
}

// TestSelectorHostKindSQL: the field compiles to a comparison on the hosts
// alias h, never a host_tags sub-query, with placeholders continuing after
// the tag conditions'.
func TestSelectorHostKindSQL(t *testing.T) {
	cases := []struct {
		expr, where string
		args        []any
	}{
		{`host.kind = client`, `h.kind = $2`, []any{"client"}},
		{`host.kind != client`, `h.kind <> $2`, []any{"client"}},
		{`host.kind in (server, client)`, `h.kind IN ($2, $3)`, []any{"server", "client"}},
		{`role = db and host.kind = server`,
			`EXISTS (SELECT 1 FROM host_tags t WHERE t.host_id = h.id AND t.key = $2 AND t.value = $3) AND h.kind = $4`,
			[]any{"role", "db", "server"}},
	}
	for _, c := range cases {
		sel, err := selector.Parse(c.expr)
		if err != nil {
			t.Fatalf("%s: %v", c.expr, err)
		}
		where, args := sel.SQL(1)
		if where != c.where {
			t.Errorf("%s: SQL = %q, want %q", c.expr, where, c.where)
		}
		if len(args) != len(c.args) {
			t.Fatalf("%s: args = %v, want %v", c.expr, args, c.args)
		}
		for i := range args {
			if args[i] != c.args[i] {
				t.Errorf("%s: args = %v, want %v", c.expr, args, c.args)
			}
		}
	}
}

// TestSelectorHostKindCanonicalString: host.kind renders like any key and
// round-trips.
func TestSelectorHostKindCanonicalString(t *testing.T) {
	sel, err := selector.Parse(`host.kind IN (server,client) AND role=db`)
	if err != nil {
		t.Fatal(err)
	}
	want := `host.kind in (client, server) and role = db`
	if got := sel.String(); got != want {
		t.Fatalf("String() = %q, want %q", got, want)
	}
	if _, err := selector.Parse(want); err != nil {
		t.Fatalf("canonical form does not re-parse: %v", err)
	}
}

// TestParseRefusesHostFields: a selector written now may name host.kind
// with a known kind and an operator that can be false; everything else
// under the reserved host. prefix is refused with a message saying why.
func TestParseRefusesHostFields(t *testing.T) {
	cases := []struct{ expr, want string }{
		{`host.name = web1`, `only host.kind`},
		{`role = db and host.zone exists`, `only host.kind`},
		{`host. = x`, `only host.kind`},
		{`host.kind = desktop`, `server or client`},
		{`host.kind in (server, laptop)`, `server or client`},
		{`host.kind != Client`, `server or client`},
		{`host.kind exists`, `always true`},
	}
	for _, c := range cases {
		_, err := selector.Parse(c.expr)
		if err == nil {
			t.Errorf("%q parsed", c.expr)
			continue
		}
		if !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "position") {
			t.Errorf("%q: error %q, want it to mention %q and a position", c.expr, err, c.want)
		}
	}
}

// TestParseStoredKeepsLegacySelectors: a selector stored before 3.59 that
// names a tag under host. still parses for evaluation — a stored selector
// that stops parsing would fail the whole organization's resolve — and
// keeps reading the tag; host.kind is the field with any value.
func TestParseStoredKeepsLegacySelectors(t *testing.T) {
	tags := map[string]string{"host.name": "web1"}
	cases := []struct {
		expr string
		want bool
	}{
		{`host.name = web1`, true},
		{`host.name exists`, true},
		{`host.zone exists`, false},
		{`host.kind = desktop`, false},
		{`host.kind != desktop`, true},
		{`host.kind exists`, true},
	}
	for _, c := range cases {
		sel, err := selector.ParseStored(c.expr)
		if err != nil {
			t.Fatalf("%s: %v", c.expr, err)
		}
		if got := sel.Matches("server", tags); got != c.want {
			t.Errorf("%s: matches = %v, want %v", c.expr, got, c.want)
		}
	}
	if _, err := selector.ParseStored(`role = `); err == nil {
		t.Fatal("ParseStored accepted a syntax error")
	}
	sel, err := selector.ParseStored(`host.kind exists`)
	if err != nil {
		t.Fatal(err)
	}
	if where, args := sel.SQL(0); where != `TRUE` || len(args) != 0 {
		t.Fatalf("host.kind exists SQL = %q %v, want TRUE", where, args)
	}
}
