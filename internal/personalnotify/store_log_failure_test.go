package personalnotify

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/notifyprefs"
)

// TestReadStoresSurfaceDatabaseFailures fails each statement of the inbox
// and the mail and push logs in turn (testdb.QueryFailer): the stores hand
// the failure back wrapped with what they did, the driver's error still
// reachable.
func TestReadStoresSurfaceDatabaseFailures(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	inbox, mails, pushes := NewSQLStore(d), NewSQLStore(d), NewSQLStore(d)
	ctx := context.Background()
	id := uuid.Must(uuid.NewV7())
	allowed := []orgEvent{{org: id, event: notifyprefs.Event("alert.opened")}}
	now := time.Now()
	// A summary with children, so ListItems reaches its second statement.
	f := fixture{t, d}
	org, user := f.org("read-failures"), f.user("read-failures@example.test")
	f.member(org, user, "viewer")
	write(t, f, org, crits(user, "a", "b", "c"), now)

	tests := []struct {
		name, query, want string
		nth               int
		call              func() error
	}{
		{"ListItems", "ListPersonalItems", "list personal items: ", 1, func() error {
			_, err := inbox.ListItems(ctx, id, id, []notifyprefs.Event{"alert.opened"}, 5)
			return err
		}},
		{"ListItems children", "ListPersonalItemChildren", "list personal item children: ", 1, func() error {
			_, err := inbox.ListItems(ctx, user, org, []notifyprefs.Event{notifyprefs.EventAlertCritical}, 5)
			return err
		}},
		{"UnreadCounts", "CountPersonalUnread", "count unread personal items: ", 1, func() error { _, err := inbox.UnreadCounts(ctx, id); return err }},
		{"MarkRead", "MarkPersonalItemRead", "mark personal item read: ", 1, func() error { _, err := inbox.MarkRead(ctx, id, id, now); return err }},
		{"MarkRead lookup", "PersonalItemExists", "look up personal item: ", 1, func() error { _, err := inbox.MarkRead(ctx, id, id, now); return err }},
		{"MarkAllRead", "MarkPersonalItemsRead", "mark personal items read: ", 1, func() error { return inbox.MarkAllRead(ctx, id, id, now) }},
		{"ListMails", "ListPersonalMails", "list personal mails: ", 1, func() error { _, err := mails.ListMails(ctx, id, allowed, 5); return err }},
		{"MailLanguage", "PersonalMailLanguage", "read personal mail language: ", 1, func() error { _, err := mails.MailLanguage(ctx, id); return err }},
		{"ListPushes", "ListPersonalPushes", "list personal pushes: ", 1, func() error { _, err := pushes.ListPushes(ctx, id, allowed, 5); return err }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			failer.Fail(tt.query, tt.nth)
			defer failer.Reset()
			err := tt.call()
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tt.want) {
				t.Fatalf("error = %v, want one wrapping context.Canceled behind %q", err, tt.want)
			}
		})
	}
}
