package schema_test

import (
	"reflect"
	"testing"

	"github.com/noixdev/pulsix/internal/inventory/schema"
)

// TestHoldsSecret: a field holds a secret when it is secret-typed, when its
// list items do, or when any sub-field at any depth does.
func TestHoldsSecret(t *testing.T) {
	secret := schema.Field{Name: "pw", Type: schema.TypeSecret}
	plain := schema.Field{Name: "user", Type: schema.TypeString}
	for name, c := range map[string]struct {
		f    schema.Field
		want bool
	}{
		"a secret":                 {secret, true},
		"a string":                 {plain, false},
		"a list of secrets":        {schema.Field{Name: "keys", Type: schema.TypeList, Item: &schema.Field{Type: schema.TypeSecret}}, true},
		"a list of strings":        {schema.Field{Name: "tags", Type: schema.TypeList, Item: &schema.Field{Type: schema.TypeString}}, false},
		"an object with a secret":  {schema.Field{Name: "db", Type: schema.TypeObject, Fields: []schema.Field{plain, secret}}, true},
		"an object without one":    {schema.Field{Name: "db", Type: schema.TypeObject, Fields: []schema.Field{plain}}, false},
		"a secret two levels down": {schema.Field{Name: "a", Type: schema.TypeObject, Fields: []schema.Field{{Name: "b", Type: schema.TypeObject, Fields: []schema.Field{secret}}}}, true},
	} {
		if got := schema.HoldsSecret(c.f); got != c.want {
			t.Errorf("%s: HoldsSecret = %v, want %v", name, got, c.want)
		}
	}
}

// TestStraySealedLooksInsideLists: a sealed value inside a list stored
// under a field that is no longer a list of secrets is a stray, named by
// its index.
func TestStraySealedLooksInsideLists(t *testing.T) {
	fields := []schema.Field{{Name: "cfg", Type: schema.TypeString}}
	values := map[string]any{"cfg": []any{"plain", schema.Sealed([]byte("x"))}}
	got := schema.StraySealed(fields, values)
	want := []schema.StrayValue{{Path: "cfg[1]", Container: true}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("StraySealed = %+v, want %+v", got, want)
	}
}

// TestMaskDeclaredCopiesLists: masking leaves a list of plain values as a
// copy the caller may change without touching the stored values.
func TestMaskDeclaredCopiesLists(t *testing.T) {
	fields := []schema.Field{{Name: "ports", Type: schema.TypeList, Item: &schema.Field{Type: schema.TypeInt}}, {Name: "pw", Type: schema.TypeSecret}}
	values := map[string]any{"ports": []any{80, 443}, "pw": "", "extra": []any{map[string]any{"k": "v"}}}
	got := schema.MaskDeclared(fields, values)
	if !reflect.DeepEqual(got["ports"], []any{80, 443}) || got["pw"] != "" {
		t.Fatalf("masked = %#v", got)
	}
	got["ports"].([]any)[0] = 1
	got["extra"].([]any)[0].(map[string]any)["k"] = "changed"
	if values["ports"].([]any)[0] != 80 || values["extra"].([]any)[0].(map[string]any)["k"] != "v" {
		t.Fatal("the masked copy shares the stored values")
	}
}
