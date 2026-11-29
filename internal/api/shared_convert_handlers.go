package api

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/repos"
)

// Backlog 2.149: an instance admin turns an organization's own repository
// into a shared one ("Make shared") and a shared one back into one
// organization's own ("Make organization-only"). Same posture as
// registerSharedRepoRoutes: root API, requireInstanceAdmin on every verb,
// errors through mapSharedErr (the one mapper allowed to name
// organizations).

// orgRefDTO names an organization in an instance-admin response.
type orgRefDTO struct {
	ID   string `json:"id"`
	Slug string `json:"slug"`
	Name string `json:"name"`
}

// orgRef resolves id for an instance admin; a lookup failure falls back to
// the id (resolveOrgLabel's reasoning).
func orgRef(ctx context.Context, deps Deps, id uuid.UUID) orgRefDTO {
	org, err := deps.Tenancy.GetOrgByID(ctx, id)
	if err != nil {
		slog.ErrorContext(ctx, "resolve organization for an instance-admin response", "org_id", id, "err", err)
		return orgRefDTO{ID: id.String(), Slug: id.String(), Name: id.String()}
	}
	return orgRefDTO{ID: id.String(), Slug: org.Slug, Name: org.Name}
}

func orgRefs(ctx context.Context, deps Deps, ids []uuid.UUID) []orgRefDTO {
	out := make([]orgRefDTO, len(ids))
	for i, id := range ids {
		out[i] = orgRef(ctx, deps, id)
	}
	return out
}

type sharePreviewInput struct {
	OrgID  string `query:"org_id" required:"true"`
	RepoID string `query:"repo_id" required:"true"`
}

// sharePreviewDTO is what "Make shared" would do: the definition it
// creates (from the repository's own fields), how many other organizations
// get a projection, the organizations whose own repository of the same
// name blocks it, and those with their own repository at the same address
// (information only; they keep it).
type sharePreviewDTO struct {
	Name        string      `json:"name"`
	URL         string      `json:"url"`
	Branch      string      `json:"branch"`
	Subpath     string      `json:"subpath"`
	Projections int         `json:"projections"`
	NameTakenBy []orgRefDTO `json:"name_taken_by"`
	SameURL     []orgRefDTO `json:"same_url"`
}

type sharePreviewOutput struct {
	Body struct {
		Preview sharePreviewDTO `json:"preview"`
	}
}

type shareInput struct {
	Body struct {
		OrgID  string `json:"org_id"`
		RepoID string `json:"repo_id"`
	}
}

type unsharePreviewInput struct {
	ID string `path:"id"`
}

// unshareOrgDTO is one organization's projection of the shared repository
// in the "Make organization-only" preview.
type unshareOrgDTO struct {
	Org    orgRefDTO `json:"org"`
	RepoID string    `json:"repo_id"`
	// Origin is the organization the repository was made shared from.
	Origin bool `json:"origin"`
	// Configured: a credential or vault identity is bound (removed with the
	// projection; not usage).
	Configured bool `json:"configured"`
	// Uses lists what in the organization uses the projection; empty when
	// nothing does. Any organization other than the chosen one with uses
	// blocks the change.
	Uses []string `json:"uses" enum:"job_template,schedule,run,job_trigger,playbook"`
}

type unsharePreviewDTO struct {
	Definition repoDefinitionDTO `json:"definition"`
	// Templates are the job template definitions that resolve against the
	// shared repository; any blocks the change.
	Templates     []string        `json:"templates"`
	Organizations []unshareOrgDTO `json:"organizations"`
}

type unsharePreviewOutput struct {
	Body struct {
		Preview unsharePreviewDTO `json:"preview"`
	}
}

type unshareInput struct {
	ID   string `path:"id"`
	Body struct {
		OrgID string `json:"org_id" doc:"The organization that keeps the repository as its own"`
	}
}

type unshareOutput struct {
	Body struct {
		OrgID  string `json:"org_id"`
		RepoID string `json:"repo_id"`
	}
}

func registerSharedRepoConversionRoutes(hapi huma.API, deps Deps) {
	huma.Get(hapi, "/api/v1/admin/repos/definitions/share-preview", func(ctx context.Context, in *sharePreviewInput) (*sharePreviewOutput, error) {
		if _, err := requireInstanceAdmin(ctx); err != nil {
			return nil, err
		}
		orgID, err := parseUUID(in.OrgID, "org id")
		if err != nil {
			return nil, err
		}
		repoID, err := parseUUID(in.RepoID, "repo id")
		if err != nil {
			return nil, err
		}
		p, err := deps.SharedConversions.PreviewShare(ctx, orgID, repoID)
		if err != nil {
			return nil, mapSharedErr(ctx, deps, err)
		}
		out := &sharePreviewOutput{}
		out.Body.Preview = sharePreviewDTO{
			Name: p.Repo.Name, URL: repos.RedactURL(p.Repo.URL), Branch: p.Repo.Branch, Subpath: p.Repo.Subpath,
			Projections: p.Projections, NameTakenBy: orgRefs(ctx, deps, p.NameTakenBy), SameURL: orgRefs(ctx, deps, p.SameURL),
		}
		return out, nil
	})

	huma.Post(hapi, "/api/v1/admin/repos/definitions/share", func(ctx context.Context, in *shareInput) (*repoDefinitionDetailOutput, error) {
		p, err := requireInstanceAdmin(ctx)
		if err != nil {
			return nil, err
		}
		orgID, err := parseUUID(in.Body.OrgID, "org id")
		if err != nil {
			return nil, err
		}
		repoID, err := parseUUID(in.Body.RepoID, "repo id")
		if err != nil {
			return nil, err
		}
		d, err := deps.SharedConversions.Share(ctx, orgID, repoID)
		if err != nil {
			return nil, mapSharedErr(ctx, deps, err)
		}
		// Scoped to the organization whose repository changed hands, so its
		// own activity log shows it (plan ruling R12); nothing about any
		// other organization goes into the event.
		setAuditScope(ctx, &orgID, p.UserID)
		setAuditObject(ctx, d.ID.String(), "made repository "+d.Name+" shared with every organization")
		setAuditMeta(ctx, "repo_id", repoID.String())
		return repoDefinitionDetail(d), nil
	}, func(o *huma.Operation) { o.DefaultStatus = http.StatusCreated }, withAudit("shareOrgRepo", "shared_repo"))

	huma.Get(hapi, "/api/v1/admin/repos/definitions/{id}/unshare-preview", func(ctx context.Context, in *unsharePreviewInput) (*unsharePreviewOutput, error) {
		if _, err := requireInstanceAdmin(ctx); err != nil {
			return nil, err
		}
		id, err := parseUUID(in.ID, "repo definition id")
		if err != nil {
			return nil, err
		}
		p, err := deps.SharedConversions.PreviewUnshare(ctx, id)
		if err != nil {
			return nil, mapSharedErr(ctx, deps, err)
		}
		out := &unsharePreviewOutput{}
		out.Body.Preview = unsharePreviewDTO{
			Definition: toRepoDefinitionDTO(p.Definition), Templates: p.Templates,
			Organizations: make([]unshareOrgDTO, len(p.Usage)),
		}
		if out.Body.Preview.Templates == nil {
			out.Body.Preview.Templates = []string{}
		}
		for i, u := range p.Usage {
			uses := u.Reasons()
			if uses == nil {
				uses = []string{}
			}
			out.Body.Preview.Organizations[i] = unshareOrgDTO{
				Org: orgRef(ctx, deps, u.OrgID), RepoID: u.RepoID.String(),
				Origin:     p.Definition.OriginOrgID != nil && *p.Definition.OriginOrgID == u.OrgID,
				Configured: u.Configured, Uses: uses,
			}
		}
		return out, nil
	})

	huma.Post(hapi, "/api/v1/admin/repos/definitions/{id}/unshare", func(ctx context.Context, in *unshareInput) (*unshareOutput, error) {
		p, err := requireInstanceAdmin(ctx)
		if err != nil {
			return nil, err
		}
		id, err := parseUUID(in.ID, "repo definition id")
		if err != nil {
			return nil, err
		}
		orgID, err := parseUUID(in.Body.OrgID, "org id")
		if err != nil {
			return nil, err
		}
		res, err := deps.SharedConversions.Unshare(ctx, id, orgID)
		if err != nil {
			return nil, mapSharedErr(ctx, deps, err)
		}
		setAuditScope(ctx, &orgID, p.UserID)
		setAuditObject(ctx, id.String(), "made shared repository "+res.Definition.Name+" organization-only")
		setAuditMeta(ctx, "repo_id", res.RepoID.String())
		// Every organization that lost its copy gets an event of its own
		// (plan ruling R15): it names the repository and that an instance
		// administrator did it, and no other organization.
		for _, lost := range res.Removed {
			recordOrgEvent(ctx, deps, lost, p.UserID, "POST unshareRepoDefinition", "shared_repo", id.String(),
				"shared repository "+res.Definition.Name+" was made organization-only by an instance administrator and removed from this organization")
		}
		out := &unshareOutput{}
		out.Body.OrgID, out.Body.RepoID = orgID.String(), res.RepoID.String()
		return out, nil
	}, withAudit("unshareRepoDefinition", "shared_repo"))
}
