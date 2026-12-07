package api

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	"github.com/noixdev/pulsix/internal/tenancy"
)

type orgRunNotifyInput struct {
	Org  string `path:"org"`
	Body RunNotifyRulesBody
}

// registerOrgRunNotifyRoutes wires the organization's run rules (backlog
// 2.157): the channels that hear about every run of a job template, by
// outcome. Reading needs channels.read, replacing channels.write, like the
// run request notifications.
func registerOrgRunNotifyRoutes(hapi huma.API, deps Deps) {
	huma.Get(hapi, "/api/v1/orgs/{org}/run-notifications", func(ctx context.Context, in *struct {
		Org string `path:"org"`
	}) (*runNotifyRulesOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermChannelsRead)
		if err != nil {
			return nil, err
		}
		rules, err := deps.Notify.OrgRunRules(ctx, scope.OrgID)
		if err != nil {
			return nil, mapNotifyErr(ctx, err)
		}
		return runNotifyRulesOut(rules), nil
	})

	huma.Put(hapi, "/api/v1/orgs/{org}/run-notifications", func(ctx context.Context, in *orgRunNotifyInput) (*runNotifyRulesOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermChannelsWrite)
		if err != nil {
			return nil, err
		}
		rules, err := runNotifyRules(in.Body)
		if err != nil {
			return nil, err
		}
		stored, err := deps.Notify.SetOrgRunRules(ctx, scope.OrgID, rules)
		if err != nil {
			return nil, mapNotifyErr(ctx, err)
		}
		setAuditObject(ctx, "", "updated the organization's run notifications")
		return runNotifyRulesOut(stored), nil
	}, withAudit("setOrgRunNotifications", "channel"))
}
