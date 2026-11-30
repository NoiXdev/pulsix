package personalnotify

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/notifyprefs"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// deliver fans every notice out, writes the items, records who was told
// about an alert and forgets the told of resolved alerts.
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
	var ds []delivery
	told := map[uuid.UUID][]uuid.UUID{}
	for _, nt := range p.notices {
		groups, err := p.hostGroups(ctx, nt.HostID)
		if err != nil {
			return err
		}
		users := fanOut(nt, members, prefs, p.org, groups, nil)
		for _, u := range users {
			ds = append(ds, delivery{user: u, event: nt.Event, subject: nt.Subject, link: nt.Link})
		}
		if nt.AlertID != uuid.Nil {
			told[nt.AlertID] = users
		}
	}
	more, err := p.resolve(ctx, members, prefs)
	if err != nil {
		return err
	}
	ds = append(ds, more...)
	if err := writeItems(ctx, p.q, p.org, ds, p.now, p.n.newID); err != nil {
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

// resolve tells the told persons of every resolved alert who want the
// resolved row, and forgets them and the alert's announcements. A resolve
// reaches the told through a mute (ruling R21, 2.147's all-clear).
func (p *pass) resolve(ctx context.Context, members []member, prefs *notifyprefs.Prefs) ([]delivery, error) {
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
	var ds []delivery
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
		for _, u := range fanOut(nt, members, prefs, p.org, groups, told[id]) {
			ds = append(ds, delivery{user: u, event: nt.Event, subject: nt.Subject, link: nt.Link})
		}
	}
	if err := p.q.DeletePersonalAlertTold(ctx, gen.DeletePersonalAlertToldParams{OrgID: p.org, AlertIds: p.resolved}); err != nil {
		return nil, fmt.Errorf("forget who was told: %w", err)
	}
	if err := p.q.DeletePersonalAlertAnnounced(ctx, gen.DeletePersonalAlertAnnouncedParams{OrgID: p.org, AlertIds: p.resolved}); err != nil {
		return nil, fmt.Errorf("forget the announcements: %w", err)
	}
	return ds, nil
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
