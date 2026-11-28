package rules

import (
	"context"
	"sync"

	"github.com/google/uuid"
)

// batchMemo holds what one evaluation batch reads once per organization
// rather than once per host (backlog 3.32): the organization's decoded
// rules. ProcessDue binds one to the context every host of its batch is
// evaluated under, so it lives exactly as long as the batch; the next
// batch reads afresh. Hosts of several organizations share a batch, so it
// is keyed by the organization of each host's own cursor row.
//
// Rules have no generation to check a memo against (the resolve inputs
// do, and are cached by internal/checks under it). A rule edit committed
// mid-batch therefore reaches the rest of that batch's hosts of its
// organization at their next evaluation instead — which is already when
// it reaches every other host, since a rule write marks no host dirty.
type batchMemo struct {
	mu    sync.Mutex
	rules map[uuid.UUID][]Rule
}

type batchMemoKey struct{}

// withBatchMemo binds a fresh memo to ctx.
func withBatchMemo(ctx context.Context) context.Context {
	return context.WithValue(ctx, batchMemoKey{}, &batchMemo{rules: map[uuid.UUID][]Rule{}})
}

// batchMemoFrom is ctx's memo, or nil outside a batch (a direct Load),
// which reads everything afresh.
func batchMemoFrom(ctx context.Context) *batchMemo {
	m, _ := ctx.Value(batchMemoKey{}).(*batchMemo)
	return m
}

// orgRules returns orgID's rules from the memo, or false.
func (m *batchMemo) orgRules(orgID uuid.UUID) ([]Rule, bool) {
	if m == nil {
		return nil, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rules[orgID]
	return r, ok
}

// keepOrgRules remembers orgID's rules for the rest of the batch.
func (m *batchMemo) keepOrgRules(orgID uuid.UUID, r []Rule) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rules[orgID] = r
}
