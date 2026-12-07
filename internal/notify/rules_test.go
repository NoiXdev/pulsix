package notify

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/noixdev/pulsix/internal/db/gen"
)

// fakeRuleStore backs TestOrgScheduleCategoriesUnionsAcrossChannels: a
// minimal RuleStore that only needs to answer OrgScheduleCategories, since
// that is the one Service method under test here. rows is keyed by
// schedule id, exactly what the real store returns (one org per call).
type fakeRuleStore struct {
	rows map[uuid.UUID][][]string
	// replaced records the last Replace{Trigger,Template,OrgRun}Rules call,
	// keyed "trigger", "template" or "org".
	replaced map[string][]ChannelRule
}

func (f fakeRuleStore) ScheduleRules(context.Context, uuid.UUID, uuid.UUID) ([]ChannelRule, error) {
	return nil, nil
}
func (f fakeRuleStore) ReplaceScheduleRules(context.Context, uuid.UUID, uuid.UUID, []ChannelRule) error {
	return nil
}
func (f fakeRuleStore) OrgScheduleCategories(context.Context, uuid.UUID) (map[uuid.UUID][][]string, error) {
	return f.rows, nil
}
func (f fakeRuleStore) TriggerRules(context.Context, uuid.UUID, uuid.UUID) ([]ChannelRule, error) {
	return f.replaced["trigger"], nil
}
func (f fakeRuleStore) ReplaceTriggerRules(_ context.Context, _, _ uuid.UUID, rules []ChannelRule) error {
	f.replaced["trigger"] = rules
	return nil
}
func (f fakeRuleStore) TemplateRules(context.Context, uuid.UUID, uuid.UUID) ([]ChannelRule, error) {
	return f.replaced["template"], nil
}
func (f fakeRuleStore) ReplaceTemplateRules(_ context.Context, _, _ uuid.UUID, rules []ChannelRule) error {
	f.replaced["template"] = rules
	return nil
}

func (f fakeRuleStore) OrgRunRules(context.Context, uuid.UUID) ([]ChannelRule, error) {
	return f.replaced["org"], nil
}
func (f fakeRuleStore) ReplaceOrgRunRules(_ context.Context, _ uuid.UUID, rules []ChannelRule) error {
	f.replaced["org"] = rules
	return nil
}

// TestRunRuleOwnersRefuseSkipped (backlog 2.72): a trigger's and a
// template's rules take failure, change and success; skipped is a schedule
// decision's category and is refused before anything is stored.
func TestRunRuleOwnersRefuseSkipped(t *testing.T) {
	org, owner, ch := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	store := fakeRuleStore{replaced: map[string][]ChannelRule{}}
	svc := NewService(Deps{Rules: store})
	ctx := context.Background()
	skipped := []Rule{{On: CategorySkipped, Channels: []uuid.UUID{ch}}}
	if _, err := svc.SetTriggerRules(ctx, org, owner, skipped); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("trigger skipped = %v, want ErrInvalidInput", err)
	}
	if _, err := svc.SetTemplateRules(ctx, org, owner, skipped, nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("template skipped = %v, want ErrInvalidInput", err)
	}
	if len(store.replaced) != 0 {
		t.Fatalf("a refused set stored %+v", store.replaced)
	}
	ok := []Rule{{On: CategorySuccess, Channels: []uuid.UUID{ch}}, {On: CategoryFailure, Channels: []uuid.UUID{ch}}}
	views, err := svc.SetTriggerRules(ctx, org, owner, ok)
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 2 || views[0].On != CategoryFailure || views[1].On != CategorySuccess {
		t.Fatalf("trigger views = %+v", views)
	}
	if _, err := svc.SetTemplateRules(ctx, org, owner, ok[:1], nil); err != nil {
		t.Fatal(err)
	}
	if got := store.replaced["template"]; len(got) != 1 || len(got[0].Events) != 1 || got[0].Events[0] != CategorySuccess {
		t.Fatalf("template stored = %+v", got)
	}
}

func TestMergeAndSplitRules(t *testing.T) {
	a, b, c := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	merged, err := mergeRules(Categories(), []Rule{
		{On: CategoryChange, Channels: []uuid.UUID{b}},
		{On: CategoryFailure, Channels: []uuid.UUID{a, b}},
		{On: CategorySkipped, Channels: []uuid.UUID{c}},
		{On: CategoryFailure, Channels: []uuid.UUID{a}}, // repeated: merged away
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(merged) != 3 || merged[0].ChannelID != b || len(merged[0].Events) != 2 ||
		merged[0].Events[0] != CategoryFailure || merged[0].Events[1] != CategoryChange {
		t.Fatalf("merged = %+v", merged)
	}
	merged[0].ChannelName, merged[1].ChannelName, merged[2].ChannelName = "b", "a", "c"
	views := splitRules(merged)
	if len(views) != 3 || views[0].On != CategoryFailure || len(views[0].Channels) != 2 ||
		views[1].On != CategoryChange || views[1].Channels[0].Name != "b" || views[2].On != CategorySkipped {
		t.Fatalf("views = %+v", views)
	}
	for _, bad := range [][]Rule{
		{{On: "always", Channels: []uuid.UUID{a}}},
		{{On: CategoryFailure}},
		make([]Rule, maxRules+1),
	} {
		if _, err := mergeRules(Categories(), bad); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("mergeRules(%v) = %v", bad, err)
		}
	}
	if got := splitRules(nil); got != nil {
		t.Fatalf("no rules = %+v", got)
	}
}

// TestMergeRulesDeduplicatesCategories covers the carry-over from the
// Task 2 review: schedule_notifications.events must never hold a category
// twice, which a Postgres CHECK cannot express — the merge is what
// guarantees it, whether a rule lists the same channel twice or two rules
// name the same (channel, category) pair. splitRules survives a stored row
// that does hold a duplicate (a hand-edited row) without listing the
// channel twice.
func TestMergeRulesDeduplicatesCategories(t *testing.T) {
	a := uuid.Must(uuid.NewV7())
	merged, err := mergeRules(Categories(), []Rule{
		{On: CategoryFailure, Channels: []uuid.UUID{a, a}},
		{On: CategoryFailure, Channels: []uuid.UUID{a}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(merged) != 1 || len(merged[0].Events) != 1 || merged[0].Events[0] != CategoryFailure {
		t.Fatalf("merged = %+v, want one channel listening to failure once", merged)
	}
	views := splitRules([]ChannelRule{{ChannelID: a, ChannelName: "a", Events: []Category{CategoryFailure, CategoryFailure}}})
	if len(views) != 1 || len(views[0].Channels) != 1 {
		t.Fatalf("views = %+v, want the channel named once", views)
	}
}

// TestOrgScheduleCategoriesUnionsAcrossChannels (2.73): a schedule with
// several channels, each listening to different categories, must report
// the union of all of them, in canonical order and without duplicates — a
// schedule with no rows at all must not appear in the result (so the
// schedules list can treat "absent" as "no notify rules", matching what
// json:"notify_on,omitempty" already does for an empty slice).
func TestOrgScheduleCategoriesUnionsAcrossChannels(t *testing.T) {
	org := uuid.Must(uuid.NewV7())
	withRules, noRules := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	svc := NewService(Deps{Rules: fakeRuleStore{rows: map[uuid.UUID][][]string{
		withRules: {
			{"failure", "change"},
			{"change", "skipped"}, // "change" repeated across channels
		},
	}}})
	got, err := svc.OrgScheduleCategories(context.Background(), org)
	if err != nil {
		t.Fatal(err)
	}
	want := []Category{CategoryFailure, CategoryChange, CategorySkipped}
	if cats := got[withRules]; len(cats) != len(want) {
		t.Fatalf("categories = %+v, want %+v", cats, want)
	} else {
		for i, c := range want {
			if cats[i] != c {
				t.Fatalf("categories = %+v, want %+v (canonical order)", cats, want)
			}
		}
	}
	if _, ok := got[noRules]; ok {
		t.Fatalf("a schedule with no rows must not appear in the result: %+v", got)
	}
}

// TestMergeRulesBoundsChannelsPerRule is backlog 2.82. The number of
// RULES was bounded in the service (maxRules), but the channels inside
// one rule only by the HTTP layer's maxItems tag — so the bound lived
// in the transport, and any other caller of SetScheduleRules could set
// a rule naming thousands of channels, each of which becomes a stored
// row and a delivery per event. The service owns its own rules.
func TestMergeRulesBoundsChannelsPerRule(t *testing.T) {
	channels := make([]uuid.UUID, maxRuleChannels+1)
	for i := range channels {
		channels[i] = uuid.Must(uuid.NewV7())
	}
	if _, err := mergeRules(Categories(), []Rule{{On: CategoryFailure, Channels: channels}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("mergeRules with %d channels = %v, want ErrInvalidInput", len(channels), err)
	}
	if _, err := mergeRules(Categories(), []Rule{{On: CategoryFailure, Channels: channels[:maxRuleChannels]}}); err != nil {
		t.Fatalf("mergeRules with exactly %d channels = %v, want it accepted", maxRuleChannels, err)
	}
	// The bound is per rule, not across the whole set: two rules may
	// each name a full list, and the same channel in both is one
	// stored row.
	merged, err := mergeRules(Categories(), []Rule{
		{On: CategoryFailure, Channels: channels[:maxRuleChannels]},
		{On: CategoryChange, Channels: channels[:maxRuleChannels]},
	})
	if err != nil {
		t.Fatalf("two full rules = %v, want them accepted", err)
	}
	if len(merged) != maxRuleChannels {
		t.Fatalf("merged = %d channel rules, want %d", len(merged), maxRuleChannels)
	}
}

// TestTemplateRulesScopeAllRuns (backlog 2.157, R5): a channel named in
// allRuns is stored with AllRuns, one no rule names is refused, and no
// allRuns leaves every row manual.
func TestTemplateRulesScopeAllRuns(t *testing.T) {
	org, tmpl := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	ch1, ch2, ch3 := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	store := fakeRuleStore{replaced: map[string][]ChannelRule{}}
	svc := NewService(Deps{Rules: store})
	ctx := context.Background()
	rules := []Rule{{On: CategoryFailure, Channels: []uuid.UUID{ch1, ch2}}}

	set, err := svc.SetTemplateRules(ctx, org, tmpl, rules, []uuid.UUID{ch2, ch2})
	if err != nil {
		t.Fatal(err)
	}
	got := store.replaced["template"]
	if len(got) != 2 || got[0].ChannelID != ch1 || got[0].AllRuns || got[1].ChannelID != ch2 || !got[1].AllRuns {
		t.Fatalf("stored = %+v", got)
	}
	if len(set.AllRuns) != 1 || set.AllRuns[0] != ch2 || len(set.Rules) != 1 {
		t.Fatalf("set = %+v", set)
	}

	store.replaced["template"] = nil
	if _, err = svc.SetTemplateRules(ctx, org, tmpl, rules, []uuid.UUID{ch3}); !errors.Is(err, ErrAllRunsWithoutRule) {
		t.Fatalf("all runs without rule = %v", err)
	}
	if store.replaced["template"] != nil {
		t.Fatalf("a refused set stored %+v", store.replaced["template"])
	}

	if set, err = svc.SetTemplateRules(ctx, org, tmpl, rules, nil); err != nil {
		t.Fatal(err)
	}
	for _, r := range store.replaced["template"] {
		if r.AllRuns {
			t.Fatalf("row %+v is all runs without a request", r)
		}
	}
	if set.AllRuns == nil || len(set.AllRuns) != 0 {
		t.Fatalf("AllRuns = %#v, want empty non-nil", set.AllRuns)
	}
}

// TestOrgRunRulesRefuseSkipped: the organization's run rules take the run
// categories only.
func TestOrgRunRulesRefuseSkipped(t *testing.T) {
	org, ch := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	store := fakeRuleStore{replaced: map[string][]ChannelRule{}}
	svc := NewService(Deps{Rules: store})
	ctx := context.Background()
	if _, err := svc.SetOrgRunRules(ctx, org, []Rule{{On: CategorySkipped, Channels: []uuid.UUID{ch}}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("skipped = %v, want ErrInvalidInput", err)
	}
	if _, ok := store.replaced["org"]; ok {
		t.Fatal("a refused set was stored")
	}
	views, err := svc.SetOrgRunRules(ctx, org, []Rule{{On: CategorySuccess, Channels: []uuid.UUID{ch}}, {On: CategoryFailure, Channels: []uuid.UUID{ch}}})
	if err != nil || len(views) != 2 || views[0].On != CategoryFailure || views[1].On != CategorySuccess {
		t.Fatalf("views = %+v, %v", views, err)
	}
	read, err := svc.OrgRunRules(ctx, org)
	if err != nil || len(read) != 2 {
		t.Fatalf("read = %+v, %v", read, err)
	}
}

// TestUnionChannelsKeepsFirstSeenOnce (backlog 2.157, ruling R1): the
// sources' channels are joined in order, each channel once where it is
// first seen; an empty source adds nothing.
func TestUnionChannelsKeepsFirstSeenOnce(t *testing.T) {
	a, b, c := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	got := unionChannels([]uuid.UUID{a, b}, []uuid.UUID{b, c}, nil, []uuid.UUID{a})
	if len(got) != 3 || got[0] != a || got[1] != b || got[2] != c {
		t.Fatalf("union = %v, want [a b c]", got)
	}
	if got := unionChannels(); len(got) != 0 {
		t.Fatalf("union of nothing = %v", got)
	}
}

// failingQuery is a gen.DBTX whose queries succeed (with no rows) until the
// fail-th, which fails.
type failingQuery struct {
	calls, fail int
}

var errQueryBroke = errors.New("query broke")

func (f *failingQuery) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errQueryBroke
}
func (f *failingQuery) Query(context.Context, string, ...any) (pgx.Rows, error) {
	f.calls++
	if f.calls == f.fail {
		return nil, errQueryBroke
	}
	return emptyRows{}, nil
}
func (f *failingQuery) QueryRow(context.Context, string, ...any) pgx.Row { return nil }

// emptyRows is a pgx.Rows without a row.
type emptyRows struct{ pgx.Rows }

func (emptyRows) Next() bool { return false }
func (emptyRows) Err() error { return nil }
func (emptyRows) Close()     {}

// TestRunChannelsNamesTheSourceThatFailed: a failed read of any of the
// three sources is returned behind that source's name.
func TestRunChannelsNamesTheSourceThatFailed(t *testing.T) {
	o := &Outbox{}
	owner, tmpl := &ruleOwner{ownerTemplate, uuid.Must(uuid.NewV7())}, uuid.Must(uuid.NewV7())
	for fail, want := range map[int]string{1: "owner's rules: ", 2: "template's all-runs rules: ", 3: "organization's run rules: "} {
		_, err := o.runChannels(context.Background(), gen.New(&failingQuery{fail: fail}), uuid.Must(uuid.NewV7()), owner, &tmpl, []string{"failure"})
		if !errors.Is(err, errQueryBroke) || !strings.HasPrefix(err.Error(), want) {
			t.Fatalf("query %d failing = %v, want %q", fail, err, want)
		}
	}
	if got, err := o.runChannels(context.Background(), gen.New(&failingQuery{}), uuid.Must(uuid.NewV7()), owner, &tmpl, []string{"failure"}); err != nil || len(got) != 0 {
		t.Fatalf("no rules = %v, %v", got, err)
	}
}
