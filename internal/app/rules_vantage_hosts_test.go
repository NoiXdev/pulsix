package app

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/hosts"
)

type fakeHostGetter struct{ err error }

func (f fakeHostGetter) GetHost(_ context.Context, _, id uuid.UUID) (hosts.Host, error) {
	if f.err != nil {
		return hosts.Host{}, f.err
	}
	return hosts.Host{ID: id}, nil
}

// TestRulesVantageHostsHostInOrg: a host the organization has is a valid
// vantage; one it does not have (another organization's included) reads
// as not in the organization, without an error; any other failure is
// handed back so the rule is not saved on a guess.
func TestRulesVantageHostsHostInOrg(t *testing.T) {
	boom := errors.New("boom")
	for _, tc := range []struct {
		name    string
		err     error
		want    bool
		wantErr error
	}{
		{name: "in the organization", want: true},
		{name: "not found", err: fmt.Errorf("get host: %w", hosts.ErrNotFound)},
		{name: "lookup fails", err: boom, wantErr: boom},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NewRulesVantageHosts(fakeHostGetter{err: tc.err}).HostInOrg(context.Background(), uuid.New(), uuid.New())
			if got != tc.want || !errors.Is(err, tc.wantErr) || (tc.wantErr == nil && err != nil) {
				t.Fatalf("HostInOrg = %v, %v; want %v, %v", got, err, tc.want, tc.wantErr)
			}
		})
	}
}
