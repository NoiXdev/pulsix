package alerts_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/paging"
	"github.com/noixdev/pulsix/internal/rules"
)

var errReadDown = errors.New("store down")

// TestServiceReadsNameTheFailingStep: List, ListPage and Get end with the
// store's failure behind the step that failed: the list itself, a host's
// windows, the open alerts' hosts, the events or the state changes.
func TestServiceReadsNameTheFailingStep(t *testing.T) {
	ctx := context.Background()
	org := uuid.New()
	id := uuid.New()
	seed := func() *fakeStore {
		f := newFakeStore()
		f.alerts[id] = alerts.Alert{ID: id, Subject: tupleSubject("cpu", "", "m"), OpenedAt: t0, Severity: rules.StateWarn, Peak: rules.StateWarn}
		return f
	}
	muted := true
	for _, c := range []struct {
		name, want string
		prepare    func(*fakeStore)
		call       func(*alerts.Service) error
	}{
		{"list", "list alerts: ", func(f *fakeStore) { f.listErr = errReadDown }, func(s *alerts.Service) error {
			_, _, err := s.List(ctx, org, alerts.Filter{}, "", 10)
			return err
		}},
		{"list: windows", "windows for ", func(f *fakeStore) { f.windowsErr = errReadDown }, func(s *alerts.Service) error {
			_, _, err := s.List(ctx, org, alerts.Filter{}, "", 10)
			return err
		}},
		{"page", "list alerts page: ", nil, func(s *alerts.Service) error {
			_, _, err := s.ListPage(ctx, org, alerts.Filter{}, paging.Page{Number: 1, Size: 10, Sort: alerts.SortOpened, Desc: true})
			return err
		}},
		{"page muted: open hosts", "open alert hosts: ", nil, func(s *alerts.Service) error {
			_, _, err := s.ListPage(ctx, org, alerts.Filter{Muted: &muted}, paging.Page{Number: 1, Size: 10, Sort: alerts.SortOpened, Desc: true})
			return err
		}},
		{"get", "", func(f *fakeStore) { f.getErr = errReadDown }, func(s *alerts.Service) error { _, err := s.Get(ctx, org, id); return err }},
		{"get: windows", "windows for ", func(f *fakeStore) { f.windowsErr = errReadDown }, func(s *alerts.Service) error { _, err := s.Get(ctx, org, id); return err }},
		{"get: events", "get alert " + id.String() + " events: ", func(f *fakeStore) { f.eventsErr = errReadDown }, func(s *alerts.Service) error {
			_, err := s.Get(ctx, org, id)
			return err
		}},
		{"get: state changes", "get alert " + id.String() + " state changes: ", func(f *fakeStore) { f.changesErr = errReadDown }, func(s *alerts.Service) error {
			_, err := s.Get(ctx, org, id)
			return err
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := seed()
			if c.prepare != nil {
				c.prepare(f)
			}
			err := c.call(alerts.NewService(f, clockAt(t0)))
			if err == nil || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want it behind %q", err, c.want)
			}
			if c.prepare != nil && !errors.Is(err, errReadDown) {
				t.Fatalf("err = %v does not wrap the store's failure", err)
			}
		})
	}
}
