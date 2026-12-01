package api

import (
	"context"
	"encoding/base64"
	"fmt"

	"github.com/danielgtaylor/huma/v2"

	"github.com/noixdev/pulsix/internal/statuspages"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// A status page's appearance and logo (backlog 5.9; plan
// docs/superpowers/plans/2026-12-01-status-pages-5C-1-theming.md R11,
// R12): set apart from the general settings, so a client written before
// keeps a page's look. internal/statuspages checks every value.

// statusLabelSetDTO is one language's label overrides; an empty or absent
// text keeps the default.
type statusLabelSetDTO struct {
	Operational string `json:"operational,omitempty" maxLength:"40"`
	Degraded    string `json:"degraded,omitempty" maxLength:"40"`
	Outage      string `json:"outage,omitempty" maxLength:"40"`
	Maintenance string `json:"maintenance,omitempty" maxLength:"40"`
	NoData      string `json:"no_data,omitempty" maxLength:"40"`
	Banner      string `json:"banner,omitempty" maxLength:"40" doc:"Replaces \"All systems operational\""`
}

type statusLabelsDTO struct {
	EN statusLabelSetDTO `json:"en"`
	DE statusLabelSetDTO `json:"de"`
}

// StatusAppearanceBody replaces a page's appearance.
type StatusAppearanceBody struct {
	AccentColor string          `json:"accent_color,omitempty" doc:"Empty for none, or six hex digits such as #1a7f5a; text on it is black or white, whichever reads better"`
	Indexable   bool            `json:"indexable,omitempty" doc:"Let search engines index the page; off by default"`
	Labels      statusLabelsDTO `json:"labels,omitempty" doc:"Per-language overrides of the public state labels and the banner, up to 40 characters each"`
}

// logoBodyBytes is the most the logo upload reads: the base64 of
// statuspages.MaxLogoInput (349 528 bytes) and the JSON around it.
const logoBodyBytes = 360 << 10

// StatusLogoBody uploads a logo.
type StatusLogoBody struct {
	Data string `json:"data" maxLength:"349528" doc:"The image file, base64: PNG or JPEG, at most 256 KB and 1024 x 1024 pixels. It is stored and served re-encoded as PNG."`
}

type statusLogoOutput struct {
	Body struct {
		Data   string `json:"data" doc:"The stored PNG, base64"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
		SHA256 string `json:"sha256"`
	}
}

func toStatusLabelSetDTO(s statuspages.LabelSet) statusLabelSetDTO {
	return statusLabelSetDTO{Operational: s.Operational, Degraded: s.Degraded, Outage: s.Outage, Maintenance: s.Maintenance, NoData: s.NoData, Banner: s.Banner}
}

func toStatusLabelsDTO(l statuspages.Labels) statusLabelsDTO {
	return statusLabelsDTO{EN: toStatusLabelSetDTO(l.EN), DE: toStatusLabelSetDTO(l.DE)}
}

func fromStatusLabelSetDTO(s statusLabelSetDTO) statuspages.LabelSet {
	return statuspages.LabelSet{Operational: s.Operational, Degraded: s.Degraded, Outage: s.Outage, Maintenance: s.Maintenance, NoData: s.NoData, Banner: s.Banner}
}

// accentText names the text colour the public page writes on accent, or
// "" without one.
func accentText(accent string) string {
	if accent == "" {
		return ""
	}
	return string(statuspages.TextOn(accent))
}

func registerStatusAppearanceRoutes(hapi huma.API, deps Deps, svc *statuspages.Service, addr statusAddressDTO) {
	huma.Put(hapi, "/api/v1/orgs/{org}/status-pages/{id}/appearance", func(ctx context.Context, in *struct {
		Org  string `path:"org"`
		ID   string `path:"id"`
		Body StatusAppearanceBody
	}) (*statusPageOutput, error) {
		scope, id, err := statusPageScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		b := in.Body
		after, _, err := svc.UpdateAppearance(ctx, scope.OrgID, id, statuspages.Appearance{
			AccentColor: b.AccentColor, Indexable: b.Indexable,
			Labels: statuspages.Labels{EN: fromStatusLabelSetDTO(b.Labels.EN), DE: fromStatusLabelSetDTO(b.Labels.DE)},
		})
		if err != nil {
			return nil, mapStatusPagesErr(ctx, err)
		}
		setAuditObject(ctx, id.String(), appearanceSummary(after))
		return statusPageOut(svc, after, addr), nil
	}, withAudit("updateStatusPageAppearance", "status_page"))

	huma.Get(hapi, "/api/v1/orgs/{org}/status-pages/{id}/logo", func(ctx context.Context, in *statusPagePath) (*statusLogoOutput, error) {
		scope, id, err := statusPageScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesRead)
		if err != nil {
			return nil, err
		}
		logo, err := svc.Logo(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapStatusPagesErr(ctx, err)
		}
		out := &statusLogoOutput{}
		out.Body.Data, out.Body.Width, out.Body.Height, out.Body.SHA256 = base64.StdEncoding.EncodeToString(logo.PNG), logo.Width, logo.Height, logo.SHA256
		return out, nil
	})

	huma.Put(hapi, "/api/v1/orgs/{org}/status-pages/{id}/logo", func(ctx context.Context, in *struct {
		Org  string `path:"org"`
		ID   string `path:"id"`
		Body StatusLogoBody
	}) (*statusPageOutput, error) {
		scope, id, err := statusPageScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		raw, err := base64.StdEncoding.DecodeString(in.Body.Data)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity("the logo must be sent as base64")
		}
		p, logo, err := svc.SetLogo(ctx, scope.OrgID, id, raw)
		if err != nil {
			return nil, mapStatusPagesErr(ctx, err)
		}
		setAuditObject(ctx, id.String(), fmt.Sprintf("set the logo of status page %q (%d × %d px)", p.Name, logo.Width, logo.Height))
		setAuditMeta(ctx, "width", logo.Width)
		setAuditMeta(ctx, "height", logo.Height)
		setAuditMeta(ctx, "bytes", len(logo.PNG))
		return statusPageOut(svc, p, addr), nil
	}, func(o *huma.Operation) {
		// What a 256 KB file needs in base64 and JSON, rather than the
		// 1 MiB default (fix round 1, finding 7).
		o.MaxBodyBytes = logoBodyBytes
	}, withAudit("setStatusPageLogo", "status_page"))

	huma.Delete(hapi, "/api/v1/orgs/{org}/status-pages/{id}/logo", func(ctx context.Context, in *statusPagePath) (*statusPageOutput, error) {
		scope, id, err := statusPageScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		p, err := svc.RemoveLogo(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapStatusPagesErr(ctx, err)
		}
		setAuditObject(ctx, id.String(), fmt.Sprintf("removed the logo of status page %q", p.Name))
		return statusPageOut(svc, p, addr), nil
	}, withAudit("removeStatusPageLogo", "status_page"))
}

// appearanceSummary describes a page's appearance for the audit log.
func appearanceSummary(p statuspages.Page) string {
	accent := "no accent"
	if p.AccentColor != "" {
		accent = "accent " + p.AccentColor
	}
	index := "hidden from search engines"
	if p.Indexable {
		index = "search engines may index it"
	}
	labels := fmt.Sprintf("%d label overrides", p.Labels.Count())
	switch p.Labels.Count() {
	case 0:
		labels = "no label overrides"
	case 1:
		labels = "1 label override"
	}
	return fmt.Sprintf("changed the appearance of status page %q: %s, %s, %s", p.Name, accent, index, labels)
}
