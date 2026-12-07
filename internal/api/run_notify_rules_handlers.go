package api

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	"github.com/noixdev/pulsix/internal/notify"
	"github.com/noixdev/pulsix/internal/tenancy"
	"github.com/noixdev/pulsix/internal/triggers"
)

// runNotifyRuleBody is one rule of a trigger or a template (backlog 2.72):
// a run's outcome only, no schedule decision's skipped.
type runNotifyRuleBody struct {
	On       string   `json:"on" enum:"failure,change,success"`
	Channels []string `json:"channels" minItems:"1" maxItems:"20" doc:"Channel ids"`
}

// RunNotifyRulesBody replaces a webhook trigger's or a job template's
// notification rules.
type RunNotifyRulesBody struct {
	Rules []runNotifyRuleBody `json:"rules" maxItems:"16"`
}

type runNotifyRuleDTO struct {
	On       string                 `json:"on" enum:"failure,change,success"`
	Channels []notifyRuleChannelDTO `json:"channels"`
}

type runNotifyRulesOutput struct {
	Body struct {
		Rules []runNotifyRuleDTO `json:"rules"`
	}
}

type runNotifyRulesInput struct {
	Org  string `path:"org"`
	ID   string `path:"id"`
	Body RunNotifyRulesBody
}

type runNotifyRulesGetInput struct {
	Org string `path:"org"`
	ID  string `path:"id"`
}

// registerRunNotifyRoutes wires the notification rules of webhook
// triggers (for the runs they start) and job templates (for their manual
// runs) as sub-resources, like a schedule's (backlog 2.72). Reading needs
// the owner's read permission; replacing needs its write permission and
// channels.read, since picking channels means seeing them. Only a
// template-run trigger starts runs, so only it carries rules.
func registerRunNotifyRoutes(hapi huma.API, deps Deps) {
	huma.Get(hapi, "/api/v1/orgs/{org}/triggers/{id}/notifications", func(ctx context.Context, in *runNotifyRulesGetInput) (*runNotifyRulesOutput, error) {
		scope, t, err := loadTrigger(ctx, deps, in.Org, in.ID, triggerRead)
		if err != nil {
			return nil, err
		}
		rules, err := deps.Notify.TriggerRules(ctx, scope.OrgID, t.ID)
		if err != nil {
			return nil, mapNotifyErr(ctx, err)
		}
		return runNotifyRulesOut(rules), nil
	})

	huma.Put(hapi, "/api/v1/orgs/{org}/triggers/{id}/notifications", func(ctx context.Context, in *runNotifyRulesInput) (*runNotifyRulesOutput, error) {
		scope, t, err := loadTrigger(ctx, deps, in.Org, in.ID, triggerWrite)
		if err != nil {
			return nil, err
		}
		if err := scopeAllowsAny(scope, []tenancy.Permission{tenancy.PermChannelsRead}); err != nil {
			return nil, err
		}
		if t.Kind != triggers.KindTemplateRun {
			return nil, huma.Error400BadRequest("only a trigger that runs a job template has notification rules")
		}
		rules, err := runNotifyRules(in.Body)
		if err != nil {
			return nil, err
		}
		stored, err := deps.Notify.SetTriggerRules(ctx, scope.OrgID, t.ID, rules)
		if err != nil {
			return nil, mapNotifyErr(ctx, err)
		}
		setAuditObject(ctx, t.ID.String(), "updated the notifications of trigger "+t.Name)
		return runNotifyRulesOut(stored), nil
	}, withAudit("setTriggerNotifications", "trigger"))

	huma.Get(hapi, "/api/v1/orgs/{org}/job-templates/{id}/notifications", func(ctx context.Context, in *runNotifyRulesGetInput) (*runNotifyRulesOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermTemplatesRead)
		if err != nil {
			return nil, err
		}
		id, err := parseUUID(in.ID, "template id")
		if err != nil {
			return nil, err
		}
		if _, err := deps.Templates.Get(ctx, scope.OrgID, id); err != nil {
			return nil, mapTemplatesErr(ctx, err)
		}
		set, err := deps.Notify.TemplateRules(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapNotifyErr(ctx, err)
		}
		return runNotifyRulesOut(set.Rules), nil
	})

	huma.Put(hapi, "/api/v1/orgs/{org}/job-templates/{id}/notifications", func(ctx context.Context, in *runNotifyRulesInput) (*runNotifyRulesOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermTemplatesWrite)
		if err != nil {
			return nil, err
		}
		if err := scopeAllowsAny(scope, []tenancy.Permission{tenancy.PermChannelsRead}); err != nil {
			return nil, err
		}
		id, err := parseUUID(in.ID, "template id")
		if err != nil {
			return nil, err
		}
		tmpl, err := deps.Templates.Get(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapTemplatesErr(ctx, err)
		}
		rules, err := runNotifyRules(in.Body)
		if err != nil {
			return nil, err
		}
		stored, err := deps.Notify.SetTemplateRules(ctx, scope.OrgID, id, rules, nil)
		if err != nil {
			return nil, mapNotifyErr(ctx, err)
		}
		setAuditObject(ctx, id.String(), "updated the notifications of job template "+tmpl.Name)
		return runNotifyRulesOut(stored.Rules), nil
	}, withAudit("setTemplateNotifications", "job_template"))
}

// runNotifyRules decodes a rules body.
func runNotifyRules(body RunNotifyRulesBody) ([]notify.Rule, error) {
	rules := make([]notify.Rule, len(body.Rules))
	for i, r := range body.Rules {
		rules[i].On = notify.Category(r.On)
		for _, raw := range r.Channels {
			ch, err := parseUUID(raw, "channel id")
			if err != nil {
				return nil, err
			}
			rules[i].Channels = append(rules[i].Channels, ch)
		}
	}
	return rules, nil
}

func runNotifyRulesOut(rules []notify.RuleView) *runNotifyRulesOutput {
	out := &runNotifyRulesOutput{}
	out.Body.Rules = make([]runNotifyRuleDTO, len(rules))
	for i, r := range rules {
		dto := runNotifyRuleDTO{On: string(r.On), Channels: make([]notifyRuleChannelDTO, len(r.Channels))}
		for j, c := range r.Channels {
			dto.Channels[j] = notifyRuleChannelDTO{ID: c.ID.String(), Name: c.Name, Kind: string(c.Kind)}
		}
		out.Body.Rules[i] = dto
	}
	return out
}
