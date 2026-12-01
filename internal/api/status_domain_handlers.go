package api

import (
	"context"
	"fmt"
	"net/url"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/noixdev/pulsix/internal/statuspages"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// A status page's custom domain (backlog 5.2; plan
// docs/superpowers/plans/2026-12-01-status-pages-5C-2-custom-domains.md
// R14, R8): set, remove and verify, apart from the page's other settings.
// internal/statuspages checks the name.

type statusDomainDTO struct {
	Domain       string     `json:"domain" doc:"The custom domain, lower case"`
	State        string     `json:"state" enum:"pending,verified,failing,unverified" doc:"pending: not verified yet; verified: served; failing: served, but its last checks failed; unverified: verified once, given up after failed checks, served no longer"`
	TXTName      string     `json:"txt_name" doc:"The name of the TXT record that proves the domain, _pulsix-status.<domain>"`
	TXTValue     string     `json:"txt_value" doc:"The value that TXT record must hold"`
	LastResult   string     `json:"last_result,omitempty" enum:"ok,not_found,mismatch,error,in_use" doc:"The last check: ok, not_found (no TXT record), mismatch (records, none with the value), error (the lookup failed or timed out), in_use (another page serves the domain); absent before the first check"`
	Failures     int        `json:"failures" doc:"Failed checks in a row"`
	VerifiedAt   *time.Time `json:"verified_at,omitempty"`
	UnverifiedAt *time.Time `json:"unverified_at,omitempty" doc:"When a verified domain was last given up"`
	CheckedAt    *time.Time `json:"checked_at,omitempty"`
	FailingSince *time.Time `json:"failing_since,omitempty"`
}

type statusDomainOutput struct {
	Body struct {
		Domain *statusDomainDTO `json:"domain,omitempty" doc:"The page's custom domain; absent without one"`
		Target string           `json:"target" doc:"The host name the domain's CNAME (or A/AAAA) record points at, from the status pages' public address; empty when none is set"`
	}
}

// StatusDomainBody claims a custom domain.
type StatusDomainBody struct {
	Domain string `json:"domain" maxLength:"260" doc:"A DNS name such as status.example.com: not this installation's own address, not under its status domain, not an IP address"`
}

func toStatusDomainDTO(d statuspages.Domain) *statusDomainDTO {
	return &statusDomainDTO{
		Domain: d.Domain, State: string(d.State()), TXTName: statuspages.TXTName(d.Domain), TXTValue: d.Token,
		LastResult: string(d.LastResult), Failures: d.Failures, VerifiedAt: d.VerifiedAt, UnverifiedAt: d.UnverifiedAt,
		CheckedAt: d.CheckedAt, FailingSince: d.FailingSince,
	}
}

func statusDomainOut(target string, d *statuspages.Domain) *statusDomainOutput {
	out := &statusDomainOutput{}
	out.Body.Target = target
	if d != nil {
		out.Body.Domain = toStatusDomainDTO(*d)
	}
	return out
}

// domainTarget is the host a custom domain's DNS record points at: the
// status pages' base URL's.
func domainTarget(svc *statuspages.Service) string {
	u, err := url.Parse(svc.Addresses().BaseURL)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// resultWords names a check's result for the audit summary.
var resultWords = map[statuspages.DomainResult]string{
	statuspages.DomainOK:       "the TXT record was found",
	statuspages.DomainNotFound: "no TXT record",
	statuspages.DomainMismatch: "the TXT record does not hold the value",
	statuspages.DomainError:    "the lookup failed",
	statuspages.DomainInUse:    "another page serves the domain",
}

func registerStatusDomainRoutes(hapi huma.API, deps Deps, svc *statuspages.Service) {
	doms := deps.StatusDomains
	if doms == nil {
		return
	}
	target := domainTarget(svc)

	huma.Get(hapi, "/api/v1/orgs/{org}/status-pages/{id}/domain", func(ctx context.Context, in *statusPagePath) (*statusDomainOutput, error) {
		scope, id, err := statusPageScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesRead)
		if err != nil {
			return nil, err
		}
		_, d, err := doms.Get(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapStatusPagesErr(ctx, err)
		}
		return statusDomainOut(target, d), nil
	})

	huma.Put(hapi, "/api/v1/orgs/{org}/status-pages/{id}/domain", func(ctx context.Context, in *struct {
		Org  string `path:"org"`
		ID   string `path:"id"`
		Body StatusDomainBody
	}) (*statusDomainOutput, error) {
		scope, id, err := statusPageScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		p, d, changed, err := doms.Set(ctx, scope.OrgID, id, in.Body.Domain)
		if err != nil {
			return nil, mapStatusPagesErr(ctx, err)
		}
		summary := fmt.Sprintf("set the custom domain of status page %q to %s; it is served once its TXT record is found", p.Name, d.Domain)
		if !changed {
			summary = fmt.Sprintf("kept the custom domain %s of status page %q", d.Domain, p.Name)
		}
		setAuditObject(ctx, id.String(), summary)
		setAuditMeta(ctx, "domain", d.Domain)
		return statusDomainOut(target, &d), nil
	}, withAudit("setStatusPageDomain", "status_page"))

	huma.Delete(hapi, "/api/v1/orgs/{org}/status-pages/{id}/domain", func(ctx context.Context, in *statusPagePath) (*statusDomainOutput, error) {
		scope, id, err := statusPageScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		p, gone, err := doms.Remove(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapStatusPagesErr(ctx, err)
		}
		setAuditObject(ctx, id.String(), fmt.Sprintf("removed the custom domain %s of status page %q; it is no longer served", gone.Domain, p.Name))
		setAuditMeta(ctx, "domain", gone.Domain)
		return statusDomainOut(target, nil), nil
	}, withAudit("removeStatusPageDomain", "status_page"))

	huma.Post(hapi, "/api/v1/orgs/{org}/status-pages/{id}/domain/verify", func(ctx context.Context, in *statusPagePath) (*statusDomainOutput, error) {
		scope, id, err := statusPageScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		p, after, before, err := doms.VerifyNow(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapStatusPagesErr(ctx, err)
		}
		outcome := "it is not verified"
		switch {
		case after.Verified() && !before.Verified():
			outcome = "it is verified and served now"
		case !after.Verified() && before.Verified():
			outcome = "it is no longer served"
		case after.Verified():
			outcome = "it stays served"
		}
		setAuditObject(ctx, id.String(), fmt.Sprintf("checked the custom domain %s of status page %q: %s; %s", after.Domain, p.Name, resultWords[after.LastResult], outcome))
		setAuditMeta(ctx, "domain", after.Domain)
		setAuditMeta(ctx, "result", string(after.LastResult))
		setAuditMeta(ctx, "verified", after.Verified())
		return statusDomainOut(target, &after), nil
	}, withAudit("verifyStatusPageDomain", "status_page"))
}
