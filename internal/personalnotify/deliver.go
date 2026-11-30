package personalnotify

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/notifyprefs"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// target is one notice to fan out: its host's monitoring groups and, for
// a resolve, the persons told about the alert (nil otherwise).
type target struct {
	nt     Notice
	groups []notifyprefs.GroupRef
	told   map[uuid.UUID]bool
}

// deliver fans every notice out once per delivery kind (4.44b R3), writes
// the in-app items, queues the mails and the pushes (4.44c R7), records
// who was told about an alert by any of them (4.44b R4) and forgets the
// told of resolved alerts.
func (p *pass) deliver(ctx context.Context) error {
	if len(p.notices) == 0 && len(p.resolved) == 0 {
		return nil
	}
	members, err := p.members(ctx)
	if err != nil {
		return err
	}
	rules, err := notifyprefs.LoadForOrg(ctx, p.q, p.org)
	if err != nil {
		return err
	}
	prefs := notifyprefs.NewPrefs(rules)
	targets := make([]target, 0, len(p.notices))
	for _, nt := range p.notices {
		groups, err := p.hostGroups(ctx, nt.HostID)
		if err != nil {
			return err
		}
		targets = append(targets, target{nt: nt, groups: groups})
	}
	more, err := p.resolve(ctx)
	if err != nil {
		return err
	}
	targets = append(targets, more...)

	inApp, byMail, byPush := make([][]uuid.UUID, len(targets)), make([][]uuid.UUID, len(targets)), make([][]uuid.UUID, len(targets))
	wantMail := false
	var pushUsers []uuid.UUID
	for i, tg := range targets {
		inApp[i] = fanOut(tg.nt, notifyprefs.KindInApp, members, prefs, p.org, tg.groups, tg.told)
		byMail[i] = fanOut(tg.nt, notifyprefs.KindEmail, members, prefs, p.org, tg.groups, tg.told)
		wantMail = wantMail || len(byMail[i]) > 0
		if p.n.push {
			byPush[i] = fanOut(tg.nt, notifyprefs.KindPush, members, prefs, p.org, tg.groups, tg.told)
			pushUsers = union(pushUsers, byPush[i])
		}
	}
	if wantMail && !p.mailReady(ctx) {
		clear(byMail)
	}
	// A push goes to the person's browsers; whoever has none gets none
	// and is not told by it (4.44c R7).
	browsers, err := browsersOf(ctx, p.q, pushUsers)
	if err != nil {
		return err
	}
	for i := range byPush {
		byPush[i] = slices.DeleteFunc(byPush[i], func(u uuid.UUID) bool { return len(browsers[u]) == 0 })
	}
	var items, mails, pushes []delivery
	told := map[uuid.UUID][]uuid.UUID{}
	for i, tg := range targets {
		nt := tg.nt
		for _, u := range inApp[i] {
			items = append(items, delivery{user: u, host: nt.HostID, event: nt.Event, subject: nt.Subject, link: nt.Link})
		}
		for _, u := range byMail[i] {
			mails = append(mails, delivery{user: u, host: nt.HostID, event: nt.Event, subject: nt.Subject, link: nt.Link})
		}
		for _, u := range byPush[i] {
			pushes = append(pushes, delivery{user: u, host: nt.HostID, event: nt.Event, subject: nt.Subject, link: nt.Link})
		}
		if tg.told == nil && nt.AlertID != uuid.Nil {
			told[nt.AlertID] = union(union(inApp[i], byMail[i]), byPush[i])
		}
	}
	if err := writeItems(ctx, p.q, p.org, items, p.now, p.n.newID); err != nil {
		return err
	}
	if err := writeMails(ctx, p.q, p.org, mails, p.n.newID); err != nil {
		return err
	}
	if err := writePushes(ctx, p.q, p.org, pushes, browsers, p.n.newID); err != nil {
		return err
	}
	for alert, users := range told {
		if len(users) == 0 {
			continue
		}
		if err := p.q.InsertPersonalAlertTold(ctx, gen.InsertPersonalAlertToldParams{OrgID: p.org, AlertID: alert, UserIds: users}); err != nil {
			return fmt.Errorf("record who was told about alert %s: %w", alert, err)
		}
	}
	return nil
}

// union is a and b without repeats, in order.
func union(a, b []uuid.UUID) []uuid.UUID {
	out := slices.Clone(a)
	for _, u := range b {
		if !slices.Contains(out, u) {
			out = append(out, u)
		}
	}
	return out
}

// mailReady reports whether the pass may queue mails: a readiness port is
// wired and says the installation's mail is set up (4.44b R6). A failing
// read counts as not set up and is logged.
func (p *pass) mailReady(ctx context.Context) bool {
	if p.n.mail == nil {
		return false
	}
	ok, err := p.n.mail.Ready(ctx)
	if err != nil {
		p.n.log.WarnContext(ctx, "personal notification: mail settings unreadable, no mail this pass", "org", p.org, "err", err)
		return false
	}
	return ok
}

// resolve is a target per resolved alert that someone was told about,
// carrying the told persons (a resolve reaches them through a mute, ruling
// R21, 2.147's all-clear); it forgets them and the alert's announcements.
func (p *pass) resolve(ctx context.Context) ([]target, error) {
	if len(p.resolved) == 0 {
		return nil, nil
	}
	rows, err := p.q.ListPersonalAlertTold(ctx, gen.ListPersonalAlertToldParams{OrgID: p.org, AlertIds: p.resolved})
	if err != nil {
		return nil, fmt.Errorf("read who was told: %w", err)
	}
	told := map[uuid.UUID]map[uuid.UUID]bool{}
	for _, r := range rows {
		if told[r.AlertID] == nil {
			told[r.AlertID] = map[uuid.UUID]bool{}
		}
		told[r.AlertID][r.UserID] = true
	}
	var out []target
	for _, id := range p.resolved {
		if len(told[id]) == 0 {
			continue
		}
		a, err := p.alert(ctx, id)
		if err != nil || a == nil {
			return nil, err
		}
		nt := alertNotice(*a, notifyprefs.EventAlertResolved)
		groups, err := p.hostGroups(ctx, nt.HostID)
		if err != nil {
			return nil, err
		}
		out = append(out, target{nt: nt, groups: groups, told: told[id]})
	}
	if err := p.q.DeletePersonalAlertTold(ctx, gen.DeletePersonalAlertToldParams{OrgID: p.org, AlertIds: p.resolved}); err != nil {
		return nil, fmt.Errorf("forget who was told: %w", err)
	}
	if err := p.q.DeletePersonalAlertAnnounced(ctx, gen.DeletePersonalAlertAnnouncedParams{OrgID: p.org, AlertIds: p.resolved}); err != nil {
		return nil, fmt.Errorf("forget the announcements: %w", err)
	}
	return out, nil
}

// hostGroups is the host's monitoring groups, asked once per pass.
func (p *pass) hostGroups(ctx context.Context, host uuid.UUID) ([]notifyprefs.GroupRef, error) {
	if host == uuid.Nil || p.n.groups == nil {
		return nil, nil
	}
	if g, ok := p.groups[host]; ok {
		return g, nil
	}
	g, err := p.n.groups.GroupsForHost(ctx, p.org, host)
	if err != nil {
		return nil, fmt.Errorf("monitoring groups of host %s: %w", host, err)
	}
	p.groups[host] = g
	return g, nil
}

func (p *pass) members(ctx context.Context) ([]member, error) {
	rows, err := p.q.ListPersonalNotifyRecipients(ctx, p.org)
	if err != nil {
		return nil, fmt.Errorf("read members: %w", err)
	}
	out := make([]member, len(rows))
	for i, r := range rows {
		extras := make([]tenancy.Permission, len(r.ExtraPermissions))
		for j, x := range r.ExtraPermissions {
			extras[j] = tenancy.Permission(x)
		}
		out[i] = member{user: r.UserID, role: tenancy.Role(r.Role), extras: extras}
	}
	return out, nil
}
