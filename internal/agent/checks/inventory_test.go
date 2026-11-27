package checks

import (
	"context"
	"sync"
	"testing"
	"time"
)

// inventoryPlugin reports one observation and an inventory per round, or
// only the observation when inv is nil.
type inventoryPlugin struct{ inv *Inventory }

func (inventoryPlugin) Name() string { return "virt" }

func (inventoryPlugin) Collect(context.Context, map[string]any) ([]Observation, error) {
	panic("an InventoryPlugin is collected through CollectInventory")
}

func (p inventoryPlugin) CollectInventory(context.Context, map[string]any) ([]Observation, *Inventory, error) {
	return []Observation{ValueObservation("node", "virt.up", 1)}, p.inv, nil
}

// TestSchedulerHandsInventoryAfterResults: the round's results reach the
// results sink first, then the inventory reaches the inventory sink,
// stamped with the check key and the round's time; a round without an
// inventory hands none.
func TestSchedulerHandsInventoryAfterResults(t *testing.T) {
	at := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		inv  *Inventory
		want int
	}{
		{"with inventory", &Inventory{Kind: "proxmox", Name: "lab"}, 1},
		{"without inventory", nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var order []string
			var got []InventoryReport
			ticks := &fakeTickers{}
			s := NewScheduler(map[string]Plugin{"virt": inventoryPlugin{inv: tc.inv}}, func() time.Time { return at }, ticks.factory(),
				WithInventorySink(func(r InventoryReport) {
					mu.Lock()
					defer mu.Unlock()
					order = append(order, "inventory")
					got = append(got, r)
				}))
			s.Apply(Config{Version: "v1", Checks: []Spec{{Key: "pve", Plugin: "virt", Interval: time.Minute}}})
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() {
				_ = s.Run(ctx, func([]Result) {
					mu.Lock()
					defer mu.Unlock()
					order = append(order, "results")
				})
				close(done)
			}()
			_, tickers := ticks.recorded()
			tickers[0].c <- at
			waitForSchedulerTest(t, 2*time.Second, func() bool {
				mu.Lock()
				defer mu.Unlock()
				return len(order) == 1+tc.want
			})
			cancel()
			<-done
			if order[0] != "results" {
				t.Fatalf("order = %v", order)
			}
			if tc.want == 1 && (got[0].CheckKey != "pve" || !got[0].At.Equal(at) || got[0].Inventory.Name != "lab") {
				t.Fatalf("report = %+v", got[0])
			}
		})
	}
}

// closingPlugin is a stateful plugin whose instances count their Close.
type closingPlugin struct {
	mu     *sync.Mutex
	closed *int
}

func (closingPlugin) Name() string { return "closing" }
func (closingPlugin) Collect(context.Context, map[string]any) ([]Observation, error) {
	return nil, nil
}
func (p closingPlugin) NewInstance() Plugin { return p }
func (p closingPlugin) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	*p.closed++
}

// TestSchedulerClosesARemovedChecksInstance (fix round 2, N5): an
// instance's Close runs when its check is removed, restarted with a new
// definition, or the scheduler stops.
func TestSchedulerClosesARemovedChecksInstance(t *testing.T) {
	var mu sync.Mutex
	closed := 0
	ticks := &fakeTickers{}
	s := NewScheduler(map[string]Plugin{"closing": closingPlugin{mu: &mu, closed: &closed}}, time.Now, ticks.factory())
	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return closed
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = s.Run(ctx, func([]Result) {}); close(done) }()
	spec := Spec{Key: "a", Plugin: "closing", Interval: time.Minute}
	s.Apply(Config{Version: "1", Checks: []Spec{spec}})
	spec.Interval = 2 * time.Minute
	s.Apply(Config{Version: "2", Checks: []Spec{spec}}) // restarted
	waitForSchedulerTest(t, 2*time.Second, func() bool { return count() == 1 })
	s.Apply(Config{Version: "3"}) // removed
	waitForSchedulerTest(t, 2*time.Second, func() bool { return count() == 2 })
	s.Apply(Config{Version: "4", Checks: []Spec{spec}})
	cancel()
	<-done
	if count() != 3 {
		t.Fatalf("closed %d times, want 3", count())
	}
}
