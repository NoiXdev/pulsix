package mcp

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/noixdev/pulsix/internal/tenancy"
)

// CatalogueTool describes one assistant tool for people (backlog 2.153):
// what tools/list tells an assistant about it, plus what decides whether a
// token is offered it.
type CatalogueTool struct {
	Name        string
	Title       string
	Description string
	ReadOnly    bool
	Destructive bool
	// Area is the token area that unlocks the tool; Permissions are the
	// area's, MinimumRole the lowest role holding all of them.
	Area        tenancy.Area
	Permissions []tenancy.Permission
	MinimumRole tenancy.Role
	// ExtraPermissions are the area's permissions a member below
	// MinimumRole may hold as an extra permission instead.
	ExtraPermissions []tenancy.Permission
	// PersonalOnly: only a personal assistant token is offered the tool
	// (it acts as the member, or its area is one an organization token
	// never holds).
	PersonalOnly bool
	// Available: the role and extras Catalogue was asked about cover the
	// tool's area.
	Available bool
	Inputs    []CatalogueInput
}

// CatalogueInput is one field of a tool's input schema.
type CatalogueInput struct {
	Name        string
	Type        string
	Description string
	Required    bool
}

// Catalogue lists every tool of the registry in its order, as tools/list
// describes them to a token that is offered all of them, with each tool's
// area facts and whether role, with extras, covers it. It is generated,
// never kept: the tools are registered on a throwaway server and listed
// over an in-memory session, and the server's own answer is read before
// it is encoded, so the input schemas are exactly what an assistant gets.
func Catalogue(ctx context.Context, role tenancy.Role, extras []tenancy.Permission) ([]CatalogueTool, error) {
	defs := registry()
	listed, err := listRegistry(ctx, defs)
	if err != nil {
		return nil, err
	}
	out := make([]CatalogueTool, 0, len(defs))
	for _, d := range defs {
		tool, ok := listed[d.name]
		if !ok {
			return nil, fmt.Errorf("catalogue: tool %s was not listed", d.name)
		}
		entry, err := catalogueEntry(d, tool)
		if err != nil {
			return nil, err
		}
		entry.Available = tenancy.RoleWithExtrasAllowsArea(role, extras, d.area)
		out = append(out, entry)
	}
	return out, nil
}

// listRegistry registers defs on a server and returns its tools/list
// answer by tool name.
func listRegistry(ctx context.Context, defs []toolDef) (map[string]*sdk.Tool, error) {
	srv := sdk.NewServer(&sdk.Implementation{Name: "pulsix", Title: "Pulsix", Version: "catalogue"}, nil)
	c := &caller{}
	for _, d := range defs {
		d.register(srv, c)
	}
	var mu sync.Mutex
	listed := map[string]*sdk.Tool{}
	srv.AddReceivingMiddleware(func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
			res, err := next(ctx, method, req)
			if r, ok := res.(*sdk.ListToolsResult); ok && err == nil {
				mu.Lock()
				for _, tl := range r.Tools {
					listed[tl.Name] = tl
				}
				mu.Unlock()
			}
			return res, err
		}
	})
	st, ct := sdk.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		return nil, fmt.Errorf("catalogue: serve: %w", err)
	}
	defer func() { _ = ss.Close() }()
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "pulsix-catalogue", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		return nil, fmt.Errorf("catalogue: connect: %w", err)
	}
	defer func() { _ = cs.Close() }()
	for _, err := range cs.Tools(ctx, nil) {
		if err != nil {
			return nil, fmt.Errorf("catalogue: list tools: %w", err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	return listed, nil
}

func catalogueEntry(d toolDef, tool *sdk.Tool) (CatalogueTool, error) {
	perms, ok := tenancy.AreaPermissions(d.area)
	if !ok {
		return CatalogueTool{}, fmt.Errorf("catalogue: tool %s: unknown area %s", d.name, d.area)
	}
	minRole, _ := tenancy.MinimumRole(d.area)
	var extras []tenancy.Permission
	for _, p := range perms {
		if tenancy.Grantable(p) {
			extras = append(extras, p)
		}
	}
	e := CatalogueTool{
		Name: tool.Name, Title: tool.Title, Description: tool.Description,
		Area: d.area, Permissions: perms, MinimumRole: minRole, ExtraPermissions: extras,
		PersonalOnly: d.personal || tenancy.PersonalOnlyArea(d.area),
	}
	if a := tool.Annotations; a != nil {
		e.ReadOnly = a.ReadOnlyHint
		e.Destructive = a.DestructiveHint != nil && *a.DestructiveHint
	}
	schema, ok := tool.InputSchema.(*jsonschema.Schema)
	if !ok {
		return CatalogueTool{}, fmt.Errorf("catalogue: tool %s: input schema is %T", d.name, tool.InputSchema)
	}
	e.Inputs = catalogueInputs(schema)
	return e, nil
}

// catalogueInputs lists a schema's properties in field order (sorted by
// name when the schema carries no order).
func catalogueInputs(s *jsonschema.Schema) []CatalogueInput {
	names := slices.Clone(s.PropertyOrder)
	for name := range s.Properties {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if len(s.PropertyOrder) == 0 {
		sort.Strings(names)
	}
	out := make([]CatalogueInput, 0, len(names))
	for _, name := range names {
		p, ok := s.Properties[name]
		if !ok {
			continue
		}
		out = append(out, CatalogueInput{
			Name: name, Type: schemaType(p), Description: p.Description,
			Required: slices.Contains(s.Required, name),
		})
	}
	return out
}

// schemaType names a property's type in a word: a nullable type by its
// non-null part, an array by its items ("array of string").
func schemaType(p *jsonschema.Schema) string {
	t := p.Type
	if t == "" {
		var parts []string
		for _, x := range p.Types {
			if x != "null" {
				parts = append(parts, x)
			}
		}
		t = strings.Join(parts, " or ")
	}
	if t == "array" && p.Items != nil {
		if item := schemaType(p.Items); item != "" {
			return "array of " + item
		}
	}
	return t
}
