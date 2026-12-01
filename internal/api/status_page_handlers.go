package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/statuspages"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// Status pages (backlog 5.1, 5.3, 5.4; spec 2026-12-01 status pages; plan
// docs/superpowers/plans/2026-12-01-status-pages-5A-1.md): pages and their
// sections here, components, the host and group cards and the preview in
// status_component_handlers.go. Every member reads (statuspages.read),
// operators write (statuspages.write). internal/statuspages validates
// every field, so the bodies carry no constraints of their own and its
// messages are the ones a person sees.

type statusAddressDTO struct {
	Available bool   `json:"available" doc:"Whether pages have an address on this installation"`
	Mode      string `json:"mode" enum:"path,domain" doc:"path: <base>/status/<slug>; domain: https://<slug>.<status domain>"`
	Reason    string `json:"reason,omitempty" enum:"no_public_url,not_https" doc:"Why pages have no address: no public address, or one that is not https"`
}

type statusPageDTO struct {
	ID             string `json:"id"`
	Slug           string `json:"slug"`
	Name           string `json:"name"`
	Description    string `json:"description"`
	Published      bool   `json:"published" doc:"Whether people without an account can open the page"`
	Language       string `json:"language" enum:"en,de" doc:"The language visitors whose browser asks for neither get"`
	Timezone       string `json:"timezone" doc:"IANA time zone; sets the day boundaries of the history"`
	URL            string `json:"url" doc:"The page's address; empty when pages have no address (see address.reason)"`
	ComponentCount int    `json:"component_count"`
	// The appearance (plan 5C-1 R11).
	AccentColor string          `json:"accent_color" doc:"Empty, or the accent colour as #rrggbb"`
	AccentText  string          `json:"accent_text" doc:"black or white: the text colour the public page writes on the accent; empty without one"`
	Indexable   bool            `json:"indexable" doc:"Whether search engines may index the page"`
	Labels      statusLabelsDTO `json:"labels" doc:"The page's overrides of the public labels; an absent text is the default"`
	LogoHash    string          `json:"logo_hash" doc:"The logo's SHA-256, or empty without one"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

// StatusPageCreateBody creates an unpublished page.
type StatusPageCreateBody struct {
	Name        string `json:"name" doc:"1 to 100 characters"`
	Slug        string `json:"slug" doc:"The page's address part: 3 to 40 lower-case letters, digits and hyphens, starting with a letter; unique across the installation"`
	Description string `json:"description,omitempty"`
	Language    string `json:"language,omitempty" doc:"en (default) or de"`
	Timezone    string `json:"timezone,omitempty" doc:"IANA time zone, default UTC"`
}

// StatusPageBody replaces a page's settings.
type StatusPageBody struct {
	StatusPageCreateBody
	Published bool `json:"published" doc:"Whether people without an account can open the page"`
}

type statusSectionDTO struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Position int    `json:"position"`
}

// StatusSectionBody names a section.
type StatusSectionBody struct {
	Title string `json:"title" doc:"1 to 100 characters"`
}

// StatusOrderBody is the full new order of a page's sections or
// components.
type StatusOrderBody struct {
	IDs []string `json:"ids" maxItems:"100" doc:"Every section (or component) of the page exactly once, in the new order"`
}

type statusPageListOutput struct {
	Body struct {
		Pages   []statusPageDTO  `json:"pages"`
		Address statusAddressDTO `json:"address"`
	}
}

type statusPageOutput struct {
	Body struct {
		Page    statusPageDTO    `json:"page"`
		Address statusAddressDTO `json:"address"`
		// LabelDefaults are the public page's own words, which the
		// editor shows where no override is set (plan 5C-1 R8).
		LabelDefaults statusLabelsDTO `json:"label_defaults"`
	}
}

type statusSectionsOutput struct {
	Body struct {
		Sections []statusSectionDTO `json:"sections"`
	}
}

type statusSectionOutput struct {
	Body struct {
		Section statusSectionDTO `json:"section"`
	}
}

type statusPagePath struct {
	Org string `path:"org"`
	ID  string `path:"id"`
}

type statusSectionPath struct {
	Org       string `path:"org"`
	ID        string `path:"id"`
	SectionID string `path:"sectionId"`
}

// registerStatusPageRoutes wires the status page routes; nothing when the
// manager has no status pages service.
func registerStatusPageRoutes(hapi huma.API, deps Deps) {
	if deps.StatusPages == nil {
		return
	}
	svc := deps.StatusPages
	addr := toStatusAddressDTO(svc.Addresses().Status())

	huma.Get(hapi, "/api/v1/orgs/{org}/status-pages", func(ctx context.Context, in *struct {
		Org string `path:"org"`
	}) (*statusPageListOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermStatusPagesRead)
		if err != nil {
			return nil, err
		}
		pages, err := svc.ListPages(ctx, scope.OrgID)
		if err != nil {
			return nil, mapStatusPagesErr(ctx, err)
		}
		out := &statusPageListOutput{}
		out.Body.Pages = make([]statusPageDTO, len(pages))
		for i, p := range pages {
			out.Body.Pages[i] = toStatusPageDTO(svc, p)
		}
		out.Body.Address = addr
		return out, nil
	})

	huma.Post(hapi, "/api/v1/orgs/{org}/status-pages", func(ctx context.Context, in *struct {
		Org  string `path:"org"`
		Body StatusPageCreateBody
	}) (*statusPageOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		b := in.Body
		p, err := svc.CreatePage(ctx, scope.OrgID, statuspages.PageInput{
			Name: b.Name, Slug: b.Slug, Description: b.Description, Language: b.Language, Timezone: b.Timezone,
		})
		if err != nil {
			return nil, mapStatusPagesErr(ctx, err)
		}
		setAuditObject(ctx, p.ID.String(), fmt.Sprintf("created status page %q at %s (not published)", p.Name, p.Slug))
		return statusPageOut(svc, p, addr), nil
	}, func(o *huma.Operation) { o.DefaultStatus = http.StatusCreated }, withAudit("createStatusPage", "status_page"))

	huma.Get(hapi, "/api/v1/orgs/{org}/status-pages/{id}", func(ctx context.Context, in *statusPagePath) (*statusPageOutput, error) {
		scope, id, err := statusPageScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesRead)
		if err != nil {
			return nil, err
		}
		p, err := svc.GetPage(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapStatusPagesErr(ctx, err)
		}
		return statusPageOut(svc, p, addr), nil
	})

	huma.Put(hapi, "/api/v1/orgs/{org}/status-pages/{id}", func(ctx context.Context, in *struct {
		Org  string `path:"org"`
		ID   string `path:"id"`
		Body StatusPageBody
	}) (*statusPageOutput, error) {
		scope, id, err := statusPageScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		b := in.Body
		after, before, err := svc.UpdatePage(ctx, scope.OrgID, id, statuspages.PageInput{
			Name: b.Name, Slug: b.Slug, Description: b.Description, Language: b.Language, Timezone: b.Timezone, Published: b.Published,
		})
		if err != nil {
			return nil, mapStatusPagesErr(ctx, err)
		}
		summary := fmt.Sprintf("updated status page %q", after.Name)
		switch {
		case after.Published && !before.Published:
			summary = fmt.Sprintf("published status page %q", after.Name)
		case !after.Published && before.Published:
			summary = fmt.Sprintf("unpublished status page %q", after.Name)
		}
		if after.Slug != before.Slug {
			summary += fmt.Sprintf("; its address changed from %s to %s", before.Slug, after.Slug)
		}
		setAuditObject(ctx, id.String(), summary)
		return statusPageOut(svc, after, addr), nil
	}, withAudit("updateStatusPage", "status_page"))

	huma.Delete(hapi, "/api/v1/orgs/{org}/status-pages/{id}", func(ctx context.Context, in *statusPagePath) (*okOutput, error) {
		scope, id, err := statusPageScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		p, err := svc.DeletePage(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapStatusPagesErr(ctx, err)
		}
		setAuditObject(ctx, id.String(), fmt.Sprintf("deleted status page %q with its %d components", p.Name, p.ComponentCount))
		return &okOutput{}, nil
	}, withAudit("deleteStatusPage", "status_page"))

	registerStatusAppearanceRoutes(hapi, deps, svc, addr)
	registerStatusDomainRoutes(hapi, deps, svc)
	registerStatusSubscriptionRoutes(hapi, deps)
	registerStatusSectionRoutes(hapi, deps, svc)
	registerStatusComponentRoutes(hapi, deps, svc)
}

func registerStatusSectionRoutes(hapi huma.API, deps Deps, svc *statuspages.Service) {
	huma.Get(hapi, "/api/v1/orgs/{org}/status-pages/{id}/sections", func(ctx context.Context, in *statusPagePath) (*statusSectionsOutput, error) {
		scope, id, err := statusPageScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesRead)
		if err != nil {
			return nil, err
		}
		list, err := svc.ListSections(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapStatusPagesErr(ctx, err)
		}
		return statusSectionsOut(list), nil
	})

	huma.Post(hapi, "/api/v1/orgs/{org}/status-pages/{id}/sections", func(ctx context.Context, in *struct {
		Org  string `path:"org"`
		ID   string `path:"id"`
		Body StatusSectionBody
	}) (*statusSectionOutput, error) {
		scope, id, err := statusPageScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		s, err := svc.CreateSection(ctx, scope.OrgID, id, in.Body.Title)
		if err != nil {
			return nil, mapStatusPagesErr(ctx, err)
		}
		setAuditObject(ctx, s.ID.String(), fmt.Sprintf("added section %q to a status page", s.Title))
		setAuditMeta(ctx, "status_page_id", id.String())
		out := &statusSectionOutput{}
		out.Body.Section = toStatusSectionDTO(s)
		return out, nil
	}, func(o *huma.Operation) { o.DefaultStatus = http.StatusCreated }, withAudit("createStatusSection", "status_page_section"))

	// Registered before the {sectionId} routes; chi prefers the static
	// segment either way.
	huma.Put(hapi, "/api/v1/orgs/{org}/status-pages/{id}/sections/order", func(ctx context.Context, in *struct {
		Org  string `path:"org"`
		ID   string `path:"id"`
		Body StatusOrderBody
	}) (*statusSectionsOutput, error) {
		scope, id, err := statusPageScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		ids, err := parseUUIDs(in.Body.IDs, "section id")
		if err != nil {
			return nil, err
		}
		list, err := svc.ReorderSections(ctx, scope.OrgID, id, ids)
		if err != nil {
			return nil, mapStatusPagesErr(ctx, err)
		}
		setAuditObject(ctx, id.String(), "reordered the sections of a status page")
		return statusSectionsOut(list), nil
	}, withAudit("reorderStatusSections", "status_page"))

	huma.Put(hapi, "/api/v1/orgs/{org}/status-pages/{id}/sections/{sectionId}", func(ctx context.Context, in *struct {
		Org       string `path:"org"`
		ID        string `path:"id"`
		SectionID string `path:"sectionId"`
		Body      StatusSectionBody
	}) (*statusSectionOutput, error) {
		scope, id, err := statusPageScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		sid, err := parseUUID(in.SectionID, "section id")
		if err != nil {
			return nil, err
		}
		s, err := svc.UpdateSection(ctx, scope.OrgID, id, sid, in.Body.Title)
		if err != nil {
			return nil, mapStatusPagesErr(ctx, err)
		}
		setAuditObject(ctx, s.ID.String(), fmt.Sprintf("renamed a status page section to %q", s.Title))
		out := &statusSectionOutput{}
		out.Body.Section = toStatusSectionDTO(s)
		return out, nil
	}, withAudit("updateStatusSection", "status_page_section"))

	huma.Delete(hapi, "/api/v1/orgs/{org}/status-pages/{id}/sections/{sectionId}", func(ctx context.Context, in *statusSectionPath) (*okOutput, error) {
		scope, id, err := statusPageScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		sid, err := parseUUID(in.SectionID, "section id")
		if err != nil {
			return nil, err
		}
		s, err := svc.DeleteSection(ctx, scope.OrgID, id, sid)
		if err != nil {
			return nil, mapStatusPagesErr(ctx, err)
		}
		setAuditObject(ctx, sid.String(), fmt.Sprintf("deleted status page section %q; its components stay on the page", s.Title))
		return &okOutput{}, nil
	}, withAudit("deleteStatusSection", "status_page_section"))
}

// statusPageScope authorizes the caller and parses the page id.
func statusPageScope(ctx context.Context, deps Deps, org, rawID string, perm tenancy.Permission) (Scope, uuid.UUID, error) {
	scope, err := requireOrg(ctx, deps, org, perm)
	if err != nil {
		return Scope{}, uuid.Nil, err
	}
	id, err := parseUUID(rawID, "status page id")
	if err != nil {
		return Scope{}, uuid.Nil, err
	}
	return scope, id, nil
}

// parseUUIDs parses a list of ids.
func parseUUIDs(raw []string, field string) ([]uuid.UUID, error) {
	out := make([]uuid.UUID, len(raw))
	for i, s := range raw {
		id, err := parseUUID(s, field)
		if err != nil {
			return nil, err
		}
		out[i] = id
	}
	return out, nil
}

func toStatusAddressDTO(st statuspages.AddressStatus) statusAddressDTO {
	return statusAddressDTO{Available: st.Available, Mode: st.Mode, Reason: st.Reason}
}

func toStatusPageDTO(svc *statuspages.Service, p statuspages.Page) statusPageDTO {
	return statusPageDTO{
		ID: p.ID.String(), Slug: p.Slug, Name: p.Name, Description: p.Description, Published: p.Published,
		Language: p.Language, Timezone: p.Timezone, URL: svc.Addresses().URL(p.Slug), ComponentCount: p.ComponentCount,
		AccentColor: p.AccentColor, AccentText: accentText(p.AccentColor), Indexable: p.Indexable,
		Labels: toStatusLabelsDTO(p.Labels), LogoHash: p.LogoHash,
		CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
	}
}

func statusPageOut(svc *statuspages.Service, p statuspages.Page, addr statusAddressDTO) *statusPageOutput {
	out := &statusPageOutput{}
	out.Body.Page = toStatusPageDTO(svc, p)
	out.Body.Address = addr
	out.Body.LabelDefaults = toStatusLabelsDTO(statuspages.DefaultLabels)
	return out
}

func toStatusSectionDTO(s statuspages.Section) statusSectionDTO {
	return statusSectionDTO{ID: s.ID.String(), Title: s.Title, Position: s.Position}
}

func statusSectionsOut(list []statuspages.Section) *statusSectionsOutput {
	out := &statusSectionsOutput{}
	out.Body.Sections = make([]statusSectionDTO, len(list))
	for i, s := range list {
		out.Body.Sections[i] = toStatusSectionDTO(s)
	}
	return out
}

func mapStatusPagesErr(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, statuspages.ErrInvalidInput):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, statuspages.ErrSlugTaken), errors.Is(err, statuspages.ErrConflict), errors.Is(err, statuspages.ErrDomainInUse):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, statuspages.ErrNotFound):
		return huma.Error404NotFound("not found")
	case errors.Is(err, statuspages.ErrTooSoon):
		return huma.Error429TooManyRequests(err.Error())
	}
	slog.ErrorContext(ctx, "status pages", "err", err)
	return huma.Error500InternalServerError("internal error")
}
