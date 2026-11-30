package app

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
)

type fakeCheckGroups struct {
	groups []checks.Group
	err    error
}

func (f fakeCheckGroups) GroupsForHost(context.Context, uuid.UUID, uuid.UUID) ([]checks.Group, error) {
	return f.groups, f.err
}

func TestPersonalGroupsCarriesThePriority(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	got, err := personalGroups{checks: fakeCheckGroups{groups: []checks.Group{{ID: a, Priority: 3}, {ID: b, Priority: -1}}}}.GroupsForHost(context.Background(), uuid.New(), uuid.New())
	if err != nil || len(got) != 2 || got[0].ID != a || got[0].Priority != 3 || got[1].Priority != -1 {
		t.Fatalf("groups = %+v, %v", got, err)
	}
	boom := errors.New("resolver down")
	if _, err := (personalGroups{checks: fakeCheckGroups{err: boom}}).GroupsForHost(context.Background(), uuid.New(), uuid.New()); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}
