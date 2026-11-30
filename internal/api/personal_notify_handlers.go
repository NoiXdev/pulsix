package api

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/notifyprefs"
	"github.com/noixdev/pulsix/internal/personalnotify"
)

// NotifyCellDTO is one cell of the person's notification matrix: the
// value stored in the scope and the value in effect, with its layer.
type NotifyCellDTO struct {
	Event         string `json:"event" enum:"run_request_waiting,device_waiting,alert_critical,alert_warning,alert_unknown,alert_resolved,run_failed"`
	Kind          string `json:"kind" enum:"in_app,email,push"`
	Value         string `json:"value" enum:"on,off,inherit" doc:"What this scope says; inherit takes the next layer's value"`
	Effective     bool   `json:"effective" doc:"Whether this notification reaches the person in this scope"`
	Source        string `json:"source" enum:"installation,org,user,user_org,user_group" doc:"The layer the effective value comes from"`
	SourceGroupID string `json:"source_group_id,omitempty" doc:"The monitoring group, when the source is user_group"`
}

// NotifyScopeDTO is one scope's matrix: the events offered there.
type NotifyScopeDTO struct {
	Events []string        `json:"events" doc:"The events offered in this scope, in display order"`
	Cells  []NotifyCellDTO `json:"cells"`
}

// NotifyGroupDTO is a monitoring group's scope.
type NotifyGroupDTO struct {
	ID       string         `json:"id" format:"uuid"`
	Name     string         `json:"name"`
	Priority int            `json:"priority"`
	Scope    NotifyScopeDTO `json:"scope"`
}

// NotifyOrgDTO is an organization's scope and its monitoring groups'.
type NotifyOrgDTO struct {
	ID     string           `json:"id" format:"uuid"`
	Slug   string           `json:"slug"`
	Name   string           `json:"name"`
	Scope  NotifyScopeDTO   `json:"scope"`
	Groups []NotifyGroupDTO `json:"groups" doc:"Monitoring groups, where the person reads alerts"`
}

// NotifyKindDTO is a delivery kind, whether it is delivered, and whether
// it can deliver now.
type NotifyKindDTO struct {
	Kind      string `json:"kind" enum:"in_app,email,push"`
	Available bool   `json:"available"`
	Ready     bool   `json:"ready" doc:"False while the kind cannot deliver (e-mail without the installation's mail settings); its cells cannot be turned on then"`
}

type notifySettingsOutput struct {
	Body struct {
		Kinds  []NotifyKindDTO `json:"kinds"`
		Person NotifyScopeDTO  `json:"person" doc:"Across all organizations"`
		Orgs   []NotifyOrgDTO  `json:"orgs"`
	}
}

// SetNotifyCellBody writes one cell of the person's own matrix.
type SetNotifyCellBody struct {
	Scope   string `json:"scope" enum:"person,org,group" doc:"Across all organizations, one organization, or one monitoring group"`
	OrgID   string `json:"org_id,omitempty" format:"uuid" doc:"The organization, for org and group"`
	GroupID string `json:"group_id,omitempty" format:"uuid" doc:"The monitoring group, for group"`
	Event   string `json:"event" enum:"run_request_waiting,device_waiting,alert_critical,alert_warning,alert_unknown,alert_resolved,run_failed"`
	Kind    string `json:"kind" enum:"in_app,email,push"`
	Value   string `json:"value" enum:"on,off,inherit"`
}

func toNotifyScope(v notifyprefs.ScopeView) NotifyScopeDTO {
	out := NotifyScopeDTO{Events: make([]string, len(v.Events)), Cells: make([]NotifyCellDTO, len(v.Cells))}
	for i, e := range v.Events {
		out.Events[i] = string(e)
	}
	for i, c := range v.Cells {
		d := NotifyCellDTO{Event: string(c.Cell.Event), Kind: string(c.Cell.Kind), Value: string(c.Value), Effective: c.Effective, Source: string(c.Source.Layer)}
		if c.Source.GroupID != uuid.Nil {
			d.SourceGroupID = c.Source.GroupID.String()
		}
		out.Cells[i] = d
	}
	return out
}

func toNotifySettings(doc notifyprefs.Document) *notifySettingsOutput {
	out := &notifySettingsOutput{}
	out.Body.Kinds = make([]NotifyKindDTO, len(doc.Kinds))
	for i, k := range doc.Kinds {
		out.Body.Kinds[i] = NotifyKindDTO{Kind: string(k.Kind), Available: k.Available, Ready: k.Ready}
	}
	out.Body.Person = toNotifyScope(doc.Person)
	out.Body.Orgs = make([]NotifyOrgDTO, len(doc.Orgs))
	for i, o := range doc.Orgs {
		d := NotifyOrgDTO{ID: o.Membership.OrgID.String(), Slug: o.Membership.Slug, Name: o.Membership.Name,
			Scope: toNotifyScope(o.Scope), Groups: make([]NotifyGroupDTO, len(o.Groups))}
		for j, g := range o.Groups {
			d.Groups[j] = NotifyGroupDTO{ID: g.Group.ID.String(), Name: g.Group.Name, Priority: g.Group.Priority, Scope: toNotifyScope(g)}
		}
		out.Body.Orgs[i] = d
	}
	return out
}

func mapNotifyPrefsErr(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, notifyprefs.ErrInvalid), errors.Is(err, notifyprefs.ErrUnavailable), errors.Is(err, notifyprefs.ErrNotReady):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, notifyprefs.ErrNotFound), errors.Is(err, personalnotify.ErrNotFound):
		return huma.Error404NotFound("not found")
	}
	slog.ErrorContext(ctx, "personal notifications", "err", err)
	return huma.Error500InternalServerError("internal error")
}

// registerPersonalNotifyRoutes wires the person's own notification
// settings and in-app list (backlog 4.44a). Like the appearance settings
// they belong to the person at the browser: an interactive session, never
// a token, and nothing is audited (plan R17).
func registerPersonalNotifyRoutes(hapi huma.API, deps Deps) {
	if deps.NotifyPrefs == nil || deps.Inbox == nil {
		return
	}
	registerNotifySettingsRoutes(hapi, deps)
	registerInboxRoutes(hapi, deps)
	if deps.PersonalMails != nil {
		registerPersonalMailRoutes(hapi, deps)
	}
	if deps.PersonalPushes != nil {
		registerPushRoutes(hapi, deps)
	}
}

// PersonalMailDTO is one line of the person's own mail log (backlog
// 4.44b): when, what and whether it went, never an error text, and only
// about events the person may still see (fix round 1, F1).
type PersonalMailDTO struct {
	ID         string     `json:"id" format:"uuid"`
	OrgName    string     `json:"org_name"`
	Event      string     `json:"event" enum:"run_request_waiting,device_waiting,alert_critical,alert_warning,alert_unknown,alert_resolved,run_failed"`
	Subject    string     `json:"subject" doc:"The mail's subject as sent, or as it would be sent now; empty for a skipped mail"`
	Status     string     `json:"status" enum:"pending,sent,failed,skipped,cancelled" doc:"skipped: at sending, the person could no longer see what it was about; cancelled: at sending, the person no longer wanted it"`
	CreatedAt  time.Time  `json:"created_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

type personalMailsOutput struct {
	Body struct {
		Mails []PersonalMailDTO `json:"mails" doc:"The newest mails first"`
	}
}

func registerPersonalMailRoutes(hapi huma.API, deps Deps) {
	huma.Get(hapi, "/api/v1/auth/me/notification-mails", func(ctx context.Context, _ *struct{}) (*personalMailsOutput, error) {
		p, err := requireInteractiveSession(ctx)
		if err != nil {
			return nil, err
		}
		mails, err := deps.PersonalMails.Recent(ctx, p.UserID)
		if err != nil {
			return nil, mapNotifyPrefsErr(ctx, err)
		}
		out := &personalMailsOutput{}
		out.Body.Mails = make([]PersonalMailDTO, len(mails))
		for i, m := range mails {
			out.Body.Mails[i] = PersonalMailDTO{ID: m.ID.String(), OrgName: m.OrgName, Event: string(m.Event), Subject: m.Subject,
				Status: m.Status, CreatedAt: m.CreatedAt, FinishedAt: m.FinishedAt}
		}
		return out, nil
	}, func(o *huma.Operation) { o.OperationID = "listNotificationMails" })
}

func registerNotifySettingsRoutes(hapi huma.API, deps Deps) {
	huma.Get(hapi, "/api/v1/auth/me/notification-settings", func(ctx context.Context, _ *struct{}) (*notifySettingsOutput, error) {
		p, err := requireInteractiveSession(ctx)
		if err != nil {
			return nil, err
		}
		doc, err := deps.NotifyPrefs.Document(ctx, p.UserID)
		if err != nil {
			return nil, mapNotifyPrefsErr(ctx, err)
		}
		return toNotifySettings(doc), nil
	})

	huma.Put(hapi, "/api/v1/auth/me/notification-settings", func(ctx context.Context, in *struct{ Body SetNotifyCellBody }) (*notifySettingsOutput, error) {
		p, err := requireInteractiveSession(ctx)
		if err != nil {
			return nil, err
		}
		sc, err := notifyScopeOf(in.Body)
		if err != nil {
			return nil, err
		}
		c := notifyprefs.Cell{Event: notifyprefs.Event(in.Body.Event), Kind: notifyprefs.Kind(in.Body.Kind)}
		if err := deps.NotifyPrefs.SetCell(ctx, p.UserID, sc, c, notifyprefs.Value(in.Body.Value)); err != nil {
			return nil, mapNotifyPrefsErr(ctx, err)
		}
		doc, err := deps.NotifyPrefs.Document(ctx, p.UserID)
		if err != nil {
			return nil, mapNotifyPrefsErr(ctx, err)
		}
		return toNotifySettings(doc), nil
	}, func(o *huma.Operation) { o.OperationID = "setNotificationSetting" })
}

func notifyScopeOf(b SetNotifyCellBody) (notifyprefs.Scope, error) {
	switch b.Scope {
	case "person":
		return notifyprefs.Scope{Layer: notifyprefs.LayerUser}, nil
	case "org", "group":
		org, err := parseUUID(b.OrgID, "organization id")
		if err != nil {
			return notifyprefs.Scope{}, err
		}
		if b.Scope == "org" {
			return notifyprefs.Scope{Layer: notifyprefs.LayerUserOrg, OrgID: org}, nil
		}
		group, err := parseUUID(b.GroupID, "group id")
		if err != nil {
			return notifyprefs.Scope{}, err
		}
		return notifyprefs.Scope{Layer: notifyprefs.LayerUserGroup, OrgID: org, GroupID: group}, nil
	}
	return notifyprefs.Scope{}, huma.Error422UnprocessableEntity("unknown scope")
}

// InboxSubjectDTO is what an item names: never a value, a detail or a
// reason.
type InboxSubjectDTO struct {
	Host        string `json:"host,omitempty" doc:"The alert's host, or its cluster"`
	Check       string `json:"check,omitempty"`
	Item        string `json:"item,omitempty"`
	Severity    string `json:"severity,omitempty"`
	RequestKind string `json:"request_kind,omitempty"`
	Template    string `json:"template,omitempty"`
	Devices     int    `json:"devices,omitempty"`
}

// InboxItemDTO is one entry of the bell's list; a summary lists its newest
// items under children.
type InboxItemDTO struct {
	ID        string          `json:"id" format:"uuid"`
	Event     string          `json:"event" enum:"run_request_waiting,device_waiting,alert_critical,alert_warning,alert_unknown,alert_resolved,run_failed"`
	Summary   bool            `json:"summary"`
	Count     int             `json:"count" doc:"How many notifications the entry stands for"`
	Subject   InboxSubjectDTO `json:"subject"`
	Link      string          `json:"link" doc:"Relative to the organization's pages (/o/<slug>/)"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
	Read      bool            `json:"read"`
	Children  []InboxItemDTO  `json:"children,omitempty"`
}

// InboxOtherDTO is another organization with unread notifications.
type InboxOtherDTO struct {
	Slug  string `json:"slug"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type inboxCountsBody struct {
	Unread int             `json:"unread" doc:"Unread notifications in this organization"`
	Others []InboxOtherDTO `json:"others" doc:"Other organizations with unread notifications"`
}

type inboxCountsOutput struct{ Body inboxCountsBody }

type inboxListOutput struct {
	Body struct {
		Unread int             `json:"unread" doc:"Unread notifications in this organization"`
		Others []InboxOtherDTO `json:"others" doc:"Other organizations with unread notifications"`
		Items  []InboxItemDTO  `json:"items"`
	}
}

type inboxOrgInput struct {
	Org string `query:"org" required:"true" doc:"The organization's slug"`
}

func toInboxItem(it personalnotify.Item) InboxItemDTO {
	d := InboxItemDTO{ID: it.ID.String(), Event: string(it.Event), Summary: it.Summary, Count: it.Count, Link: it.Link,
		CreatedAt: it.CreatedAt, UpdatedAt: it.UpdatedAt, Read: it.Read, Subject: InboxSubjectDTO(it.Subject)}
	for _, c := range it.Children {
		d.Children = append(d.Children, toInboxItem(c))
	}
	return d
}

func toInboxCounts(c personalnotify.Counts) inboxCountsBody {
	out := inboxCountsBody{Unread: c.Unread, Others: make([]InboxOtherDTO, len(c.Others))}
	for i, o := range c.Others {
		out.Others[i] = InboxOtherDTO{Slug: o.Slug, Name: o.Name, Count: o.Count}
	}
	return out
}

func registerInboxRoutes(hapi huma.API, deps Deps) {
	huma.Get(hapi, "/api/v1/auth/me/notifications", func(ctx context.Context, in *struct {
		Org   string `query:"org" required:"true" doc:"The organization's slug"`
		Limit int    `query:"limit" minimum:"0" maximum:"100" doc:"At most this many entries; 0 is the maximum"`
	}) (*inboxListOutput, error) {
		p, err := requireInteractiveSession(ctx)
		if err != nil {
			return nil, err
		}
		page, err := deps.Inbox.List(ctx, p.UserID, in.Org, in.Limit)
		if err != nil {
			return nil, mapNotifyPrefsErr(ctx, err)
		}
		out := &inboxListOutput{}
		counts := toInboxCounts(page.Counts)
		out.Body.Unread, out.Body.Others = counts.Unread, counts.Others
		out.Body.Items = make([]InboxItemDTO, len(page.Items))
		for i, it := range page.Items {
			out.Body.Items[i] = toInboxItem(it)
		}
		return out, nil
	})

	huma.Get(hapi, "/api/v1/auth/me/notifications/unread", func(ctx context.Context, in *inboxOrgInput) (*inboxCountsOutput, error) {
		p, err := requireInteractiveSession(ctx)
		if err != nil {
			return nil, err
		}
		c, err := deps.Inbox.Unread(ctx, p.UserID, in.Org)
		if err != nil {
			return nil, mapNotifyPrefsErr(ctx, err)
		}
		return &inboxCountsOutput{Body: toInboxCounts(c)}, nil
	})

	huma.Post(hapi, "/api/v1/auth/me/notifications/{id}/read", func(ctx context.Context, in *struct {
		ID string `path:"id"`
	}) (*okOutput, error) {
		p, err := requireInteractiveSession(ctx)
		if err != nil {
			return nil, err
		}
		id, err := parseUUID(in.ID, "notification id")
		if err != nil {
			return nil, err
		}
		if err := deps.Inbox.MarkRead(ctx, p.UserID, id); err != nil {
			return nil, mapNotifyPrefsErr(ctx, err)
		}
		return &okOutput{}, nil
	}, func(o *huma.Operation) { o.OperationID = "markNotificationRead" })

	huma.Post(hapi, "/api/v1/auth/me/notifications/read-all", func(ctx context.Context, in *inboxOrgInput) (*okOutput, error) {
		p, err := requireInteractiveSession(ctx)
		if err != nil {
			return nil, err
		}
		if err := deps.Inbox.MarkAllRead(ctx, p.UserID, in.Org); err != nil {
			return nil, mapNotifyPrefsErr(ctx, err)
		}
		return &okOutput{}, nil
	}, func(o *huma.Operation) { o.OperationID = "markAllNotificationsRead" })
}
