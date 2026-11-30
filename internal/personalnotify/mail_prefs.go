package personalnotify

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/notifyprefs"
)

// RuleReader is every stored cell that can decide for one person
// (notifyprefs.SQLStore.ForUser).
type RuleReader interface {
	ForUser(ctx context.Context, user uuid.UUID) ([]notifyprefs.Rule, error)
}

// MailPrefsResolver implements MailPrefs with the one resolver
// (notifyprefs.Prefs.Effective) over the person's cells and, for an
// alert, the host's monitoring groups — the pass's own inputs.
type MailPrefsResolver struct {
	rules  RuleReader
	groups GroupReader
	kind   notifyprefs.Kind
}

// NewMailPrefs wires the resolver for the e-mail column; nil groups
// resolves without the group layer.
func NewMailPrefs(rules RuleReader, groups GroupReader) *MailPrefsResolver {
	return &MailPrefsResolver{rules: rules, groups: groups, kind: notifyprefs.KindEmail}
}

// NewPushPrefs is the same resolver for the push column (4.44c R8).
func NewPushPrefs(rules RuleReader, groups GroupReader) *MailPrefsResolver {
	return &MailPrefsResolver{rules: rules, groups: groups, kind: notifyprefs.KindPush}
}

// Wants implements MailPrefs and PushPrefs: whether user's cell of the
// resolver's kind for event in org is on now, for host's groups when the
// event is an alert row.
func (p *MailPrefsResolver) Wants(ctx context.Context, user, org, host uuid.UUID, event notifyprefs.Event) (bool, error) {
	rules, err := p.rules.ForUser(ctx, user)
	if err != nil {
		return false, fmt.Errorf("read the person's notification settings: %w", err)
	}
	var groups []notifyprefs.GroupRef
	if event.AlertRow() && host != uuid.Nil && p.groups != nil {
		if groups, err = p.groups.GroupsForHost(ctx, org, host); err != nil {
			return false, fmt.Errorf("monitoring groups of host %s: %w", host, err)
		}
	}
	on, _ := notifyprefs.NewPrefs(rules).Effective(user, org, groups, notifyprefs.Cell{Event: event, Kind: p.kind})
	return on, nil
}
