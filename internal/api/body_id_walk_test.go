package api_test

import (
	"fmt"
	"maps"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/api/apitest"
)

// malformedID is the id every body field of the walk gets: not a uuid.
const malformedID = "not-a-uuid"

// bodyIDFields are the paths of a body schema's id fields: properties named
// *_id (a string) or *_ids (an array), at the top level and one level
// down, in an object ("target.host_id") or a list of objects
// ("vault_identities[].credential_id").
func (g schemaSampler) bodyIDFields(schema map[string]any, prefix string, depth int) []string {
	if ref, ok := schema["$ref"].(string); ok {
		return g.bodyIDFields(g.components[strings.TrimPrefix(ref, "#/components/schemas/")].(map[string]any), prefix, depth)
	}
	props, _ := schema["properties"].(map[string]any)
	var out []string
	for name, raw := range props {
		prop, _ := raw.(map[string]any)
		switch {
		case strings.HasSuffix(name, "_id") && schemaType(prop) == "string",
			strings.HasSuffix(name, "_ids") && schemaType(prop) == "array":
			out = append(out, prefix+name)
		case depth == 0 && schemaType(prop) == "object":
			out = append(out, g.bodyIDFields(prop, prefix+name+".", depth+1)...)
		case depth == 0 && schemaType(prop) == "array":
			if items, ok := prop["items"].(map[string]any); ok {
				out = append(out, g.bodyIDFields(items, prefix+name+"[].", depth+1)...)
			}
		}
	}
	sort.Strings(out)
	return out
}

// withMalformedID is body with the id field at path (bodyIDFields) set to
// malformedID, the objects on the way created when the body has none; a
// list of objects ("vault_identities[].credential_id") gets one sampled
// element carrying it.
func (g schemaSampler) withMalformedID(schema, body map[string]any, path string) map[string]any {
	if ref, ok := schema["$ref"].(string); ok {
		schema = g.components[strings.TrimPrefix(ref, "#/components/schemas/")].(map[string]any)
	}
	props, _ := schema["properties"].(map[string]any)
	head, rest, nested := strings.Cut(path, ".")
	if list, ok := strings.CutSuffix(head, "[]"); ok && nested {
		out := maps.Clone(body)
		items, _ := props[list].(map[string]any)["items"].(map[string]any)
		item, _ := g.sample(items).(map[string]any)
		if item == nil {
			item = map[string]any{}
		}
		out[list] = []any{g.withMalformedID(items, item, rest)}
		return out
	}
	if nested {
		inner, _ := body[head].(map[string]any)
		if inner == nil {
			inner = map[string]any{}
		}
		out := maps.Clone(body)
		sub, _ := props[head].(map[string]any)
		out[head] = g.withMalformedID(sub, inner, rest)
		return out
	}
	return withMalformedID(body, path)
}

// withMalformedID is body with its top-level id field name set to
// malformedID.
func withMalformedID(body map[string]any, path string) map[string]any {
	out := maps.Clone(body)
	head, rest, nested := strings.Cut(path, ".")
	if nested {
		inner, _ := out[head].(map[string]any)
		if inner == nil {
			inner = map[string]any{}
		}
		out[head] = withMalformedID(inner, rest)
		return out
	}
	if strings.HasSuffix(head, "_ids") {
		out[head] = []string{malformedID}
	} else {
		out[head] = malformedID
	}
	return out
}

// TestWriteRoutesRefuseAMalformedBodyID walks every write route with a
// JSON body (the instance routes that end the session aside), as the owner
// of an organization holding one of each resource who is also the
// instance's admin, and sends the route's valid body with one id field at a
// time set to a value that is not a uuid. Every such request is refused as
// the caller's mistake (400 or 422), never accepted and never a 5xx, and
// the refusal names no database internals.
func TestWriteRoutesRefuseAMalformedBodyID(t *testing.T) {
	s := apitest.New(t)
	owner := s.SeedUser("bodyid@example.test", "correct horse battery")
	makeInstanceAdmin(t, s, owner)
	c := s.LoginAs(owner)
	const slug = "bodyid"
	fixtures := walkFixtures(t, s, c, s.SeedOrg(slug, owner), slug)
	ops, gen := walkOperations(t)
	routes, fields := 0, 0
	for _, o := range ops {
		if o.method == http.MethodGet || (!isOrgRoute(o) && sessionEnding(o.path)) || strings.HasSuffix(o.path, "/stream") || !jsonBody(o) {
			continue
		}
		rb, _ := o.op["requestBody"].(map[string]any)
		if rb == nil {
			continue
		}
		schema := rb["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)
		paths := gen.bodyIDFields(schema, "", 0)
		if len(paths) == 0 {
			continue
		}
		target, body := gen.request(o, slug)
		target = withFixtureIDs(o, target, fixtures)
		key := o.method + " " + o.path
		if valid, ok := walkBodies(fixtures, slug)[key]; ok {
			body = valid
		}
		valid, ok := withFixtureBodyIDs(body, fixtures).(map[string]any)
		if !ok {
			continue
		}
		routes++
		for _, p := range paths {
			fields++
			code, text := walkCall(t, c, o.method, s.HTTP.URL+target, gen.withMalformedID(schema, valid, p))
			if code != http.StatusBadRequest && code != http.StatusUnprocessableEntity {
				t.Errorf("%s with %s %q = %d %s, want 400 or 422", key, p, malformedID, code, text)
			}
			if leaksDriverError(text) {
				t.Errorf("%s with %s %q: the answer shows a database error: %s", key, p, malformedID, text)
			}
		}
	}
	if routes < 30 || fields < routes {
		t.Fatalf("walked %d routes, %d id fields; the walk's filter broke", routes, fields)
	}
	t.Logf("walked %d routes, %d id fields", routes, fields)
}

// headerParam reports whether the operation declares the header name.
func headerParam(o walkOp, name string) bool {
	params, _ := o.op["parameters"].([]any)
	for _, p := range params {
		param, _ := p.(map[string]any)
		if param["in"] == "header" && strings.EqualFold(fmt.Sprint(param["name"]), name) {
			return true
		}
	}
	return false
}

// queryIDParams are the operation's optional query parameters that take an
// id (named *_id).
func queryIDParams(o walkOp) []string {
	params, _ := o.op["parameters"].([]any)
	var out []string
	for _, p := range params {
		param, _ := p.(map[string]any)
		if name := fmt.Sprint(param["name"]); param["in"] == "query" && strings.HasSuffix(name, "_id") {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// TestRoutesRefuseAMalformedIfMatchOrQueryID walks the same routes for the
// two other places a caller names a version or an id: every write route
// that reads If-Match gets one that is not a quoted revision, and every
// read route's id query parameter gets a value that is not a uuid. Each is
// refused as the caller's mistake (412 for the If-Match, 400 or 422 for a
// query id, or 400 or 422 for a body the route refuses first), never
// accepted and never a 5xx.
func TestRoutesRefuseAMalformedIfMatchOrQueryID(t *testing.T) {
	s := apitest.New(t)
	owner := s.SeedUser("ifmatch@example.test", "correct horse battery")
	makeInstanceAdmin(t, s, owner)
	c := s.LoginAs(owner)
	const slug = "ifmatch"
	fixtures := walkFixtures(t, s, c, s.SeedOrg(slug, owner), slug)
	ops, gen := walkOperations(t)
	ifMatch, queries := 0, 0
	for _, o := range ops {
		if (!isOrgRoute(o) && sessionEnding(o.path)) || strings.HasSuffix(o.path, "/stream") || !jsonBody(o) {
			continue
		}
		target, body := gen.request(o, slug)
		target = withFixtureIDs(o, target, fixtures)
		key := o.method + " " + o.path
		if valid, ok := walkBodies(fixtures, slug)[key]; ok {
			body = valid
		}
		body = withFixtureBodyIDs(body, fixtures)
		if o.method != http.MethodGet && headerParam(o, "If-Match") {
			ifMatch++
			resp := requestWithHeaders(t, c, o.method, s.HTTP.URL+target, body, map[string]string{"If-Match": "revision-7"})
			code, text := resp.StatusCode, mustReadBody(t, resp)
			_ = resp.Body.Close()
			if code != http.StatusPreconditionFailed && code != http.StatusBadRequest && code != http.StatusUnprocessableEntity {
				t.Errorf("%s with If-Match revision-7 = %d %s, want 412 (or 400/422)", key, code, text)
			}
		}
		if o.method == http.MethodGet {
			for _, name := range queryIDParams(o) {
				queries++
				sep := "?"
				if strings.Contains(target, "?") {
					sep = "&"
				}
				code, text := walkCall(t, c, o.method, s.HTTP.URL+target+sep+name+"="+malformedID, nil)
				if code != http.StatusBadRequest && code != http.StatusUnprocessableEntity {
					t.Errorf("%s with ?%s=%s = %d %s, want 400 or 422", key, name, malformedID, code, text)
				}
			}
		}
	}
	if ifMatch < 20 || queries < 3 {
		t.Fatalf("walked %d If-Match routes and %d query ids; the walk's filter broke", ifMatch, queries)
	}
	t.Logf("walked %d If-Match routes and %d query ids", ifMatch, queries)
}
