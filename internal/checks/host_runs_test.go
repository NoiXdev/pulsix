package checks_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
)

// TestHostRunsPluginAndCheck: a host runs a plugin when a manager
// definition or its own agent.yaml resolves one for it; narrowed to a key,
// only that check counts. A host whose local checks cannot be read is an
// error, not a no.
func TestHostRunsPluginAndCheck(t *testing.T) {
	store, matcher, roster, org := newResolverFixture()
	host := uuid.Must(uuid.NewV7())
	roster.monitored[host] = true
	putDef(store, checks.Definition{OrgID: org, Key: "cpu", Plugin: checks.PluginCPU, Interval: 30 * time.Second, Enabled: true, BindingKind: checks.BindingOrg})
	local := &fakeLocalChecks{byHost: map[uuid.UUID][]checks.LocalCheck{host: {
		{Key: "local-web", Plugin: checks.PluginHTTP, Params: map[string]any{"url": "https://example.test/"}, Interval: time.Minute},
	}}}
	svc := checks.NewService(store, checks.WithMatcher(matcher), checks.WithHostRoster(roster), checks.WithLocalChecks(local))

	for _, c := range []struct {
		plugin, key string
		want        bool
	}{
		{checks.PluginCPU, "", true},
		{checks.PluginHTTP, "", true},
		{checks.PluginHTTP, "local-web", true},
		{checks.PluginHTTP, "web", false},
		{"proxmox", "", false},
	} {
		got, err := svc.HostRunsCheck(ctx, org, host, c.plugin, c.key)
		if err != nil || got != c.want {
			t.Errorf("HostRunsCheck(%s, %q) = %v, %v; want %v", c.plugin, c.key, got, err, c.want)
		}
	}
	if got, err := svc.HostRunsPlugin(ctx, org, host, checks.PluginCPU); err != nil || !got {
		t.Fatalf("HostRunsPlugin(cpu) = %v, %v", got, err)
	}

	local.err = errors.New("agent registry down")
	if _, err := svc.HostRunsPlugin(ctx, org, host, checks.PluginCPU); !errors.Is(err, local.err) {
		t.Fatalf("unreadable local checks: %v", err)
	}
}

// TestGroupHelpers: a group's parent reads as uuid.Nil at the top level;
// the in-use refusal names the checks that probe from it and matches
// ErrConflict.
func TestGroupHelpers(t *testing.T) {
	if (checks.Group{}).Parent() != uuid.Nil {
		t.Fatal("a top-level group has a parent")
	}
	p := uuid.New()
	if (checks.Group{ParentID: &p}).Parent() != p {
		t.Fatal("parent lost")
	}
	err := &checks.GroupInUseError{Keys: []string{"dns", "web"}}
	if err.Error() != "monitoring group in use: the checks dns, web probe from it" || !errors.Is(err, checks.ErrConflict) {
		t.Fatalf("in-use refusal = %q", err.Error())
	}
}

// TestGroupNameRefusesControlCharacters: a name with a control character
// is refused before anything is read.
func TestGroupNameRefusesControlCharacters(t *testing.T) {
	store, matcher, roster, org := newResolverFixture()
	svc := checks.NewService(store, checks.WithMatcher(matcher), checks.WithHostRoster(roster))
	if _, err := svc.CreateGroup(ctx, org, checks.GroupInput{Name: "web\tservers", Selector: "role=web"}); !errors.Is(err, checks.ErrInvalidInput) {
		t.Fatalf("err = %v, want ErrInvalidInput", err)
	}
}

// TestItemsOfCheckHandsTheStoreFailureBack: the virtualization inventory's
// item read passes the store's answer through, failure included.
func TestItemsOfCheckHandsTheStoreFailureBack(t *testing.T) {
	store, _, _, org := newResolverFixture()
	store.err = errors.New("store down")
	if _, err := checks.NewService(store).ItemsOfCheck(ctx, org, uuid.New(), "pve"); !errors.Is(err, store.err) {
		t.Fatalf("err = %v", err)
	}
}
