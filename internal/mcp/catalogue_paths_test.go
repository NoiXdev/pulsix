package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/noixdev/pulsix/internal/tenancy"
)

// TestCatalogueEntryRefusesWhatItCannotDescribe: a tool with an area
// tenancy does not know, or an input schema of another kind, is a
// catalogue error naming the tool rather than a row with holes.
func TestCatalogueEntryRefusesWhatItCannotDescribe(t *testing.T) {
	tool := &sdk.Tool{Name: "probe", InputSchema: &jsonschema.Schema{Type: "object"}}
	if _, err := catalogueEntry(toolDef{name: "probe", area: "nowhere.read"}, tool); err == nil ||
		!strings.HasPrefix(err.Error(), "catalogue: tool probe: unknown area nowhere.read") {
		t.Fatalf("unknown area: %v", err)
	}
	raw := &sdk.Tool{Name: "probe", InputSchema: map[string]any{"type": "object"}}
	if _, err := catalogueEntry(toolDef{name: "probe", area: tenancy.AreaInventoryRead}, raw); err == nil ||
		!strings.HasPrefix(err.Error(), "catalogue: tool probe: input schema is map[string]interface {}") {
		t.Fatalf("raw schema: %v", err)
	}
}

// TestCatalogueInputsOrder: without a property order the inputs are sorted
// by name; with one, its order wins and a listed name the schema lacks is
// skipped.
func TestCatalogueInputsOrder(t *testing.T) {
	props := map[string]*jsonschema.Schema{"b": {Type: "string"}, "a": {Type: "integer"}, "c": {Types: []string{"null", "boolean"}}}
	names := func(in []CatalogueInput) string {
		var out []string
		for _, i := range in {
			out = append(out, i.Name+":"+i.Type)
		}
		return strings.Join(out, ",")
	}
	if got := names(catalogueInputs(&jsonschema.Schema{Properties: props})); got != "a:integer,b:string,c:boolean" {
		t.Fatalf("sorted inputs = %s", got)
	}
	ordered := &jsonschema.Schema{Properties: props, PropertyOrder: []string{"c", "gone", "b"}}
	if got := names(catalogueInputs(ordered)); got != "c:boolean,b:string,a:integer" {
		t.Fatalf("ordered inputs = %s", got)
	}
}

// TestCatalogueWithAnEndedContext: the catalogue is listed over a session
// that an ended context cannot open, which is an error, not an empty list.
func TestCatalogueWithAnEndedContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tools, err := Catalogue(ctx, tenancy.RoleOwner, nil)
	if err == nil || !strings.HasPrefix(err.Error(), "catalogue: ") {
		t.Fatalf("Catalogue = %d tools, %v; want a catalogue error", len(tools), err)
	}
}

// TestToolOfAnUnknownAreaIsNeverAllowed: no set of areas unlocks a tool
// whose own area grants nothing known.
func TestToolOfAnUnknownAreaIsNeverAllowed(t *testing.T) {
	if (toolDef{area: "nowhere.read"}).allowed([]tenancy.Area{tenancy.AreaInventoryWrite, tenancy.AreaMonitoringWrite}) {
		t.Fatal("a tool of an unknown area was allowed")
	}
}

// TestTextResultShapes: a string and raw JSON are passed as they are,
// anything else is indented JSON, and a value JSON cannot hold is an error.
func TestTextResultShapes(t *testing.T) {
	text := func(v any) string {
		t.Helper()
		res, _, err := textResult(v)
		if err != nil {
			t.Fatal(err)
		}
		return res.Content[0].(*sdk.TextContent).Text
	}
	if got := text("plain"); got != "plain" {
		t.Fatalf("string = %q", got)
	}
	if got := text(json.RawMessage(`{"a":1}`)); got != `{"a":1}` {
		t.Fatalf("raw = %q", got)
	}
	if got := text(map[string]int{"a": 1}); got != "{\n  \"a\": 1\n}" {
		t.Fatalf("value = %q", got)
	}
	if _, _, err := textResult(make(chan int)); err == nil || !strings.HasPrefix(err.Error(), "encode result: ") {
		t.Fatalf("a channel = %v", err)
	}
}

// TestWithoutSchemaLinkLeavesOtherBodiesAlone: only an object's top-level
// "$schema" is dropped; an array, invalid JSON and an object without one
// pass unchanged.
func TestWithoutSchemaLinkLeavesOtherBodiesAlone(t *testing.T) {
	for _, raw := range []string{`[1,2]`, `not json`, `{"a":1}`} {
		if got := string(withoutSchemaLink(json.RawMessage(raw))); got != raw {
			t.Errorf("withoutSchemaLink(%s) = %s", raw, got)
		}
	}
	if got := string(withoutSchemaLink(json.RawMessage(`{"$schema":"x","a":{"$schema":"y"}}`))); got != `{"a":{"$schema":"y"}}` {
		t.Fatalf("dropped = %s", got)
	}
}
