package covgate

import (
	"strings"
	"testing"
)

func TestEvaluate(t *testing.T) {
	// Every case starts from a healthy file set at 90 % (900 of 1000
	// statements) against a baseline of 90.0, so each case only states what
	// it changes.
	base := func() input {
		return input{
			label:        "Go",
			legacyPath:   "scripts/coverage/go-legacy.tsv",
			baselinePath: "scripts/coverage/go-baseline.txt",
			files: map[string]FileCount{
				"internal/a/a.go": {Covered: 880, Total: 960},
				"internal/b/b.go": {Covered: 20, Total: 40},
			},
			legacy:   map[string]hundredths{"internal/b/b.go": 5000},
			baseline: 9000,
		}
	}

	tests := []struct {
		name       string
		edit       func(*input)
		wantFail   []string
		wantWarn   []string
		wantNotice []string
		passes     bool
	}{
		{
			name:   "healthy set passes",
			edit:   func(*input) {},
			passes: true,
		},
		{
			name: "new file under floor fails",
			edit: func(in *input) {
				in.files["internal/c/c.go"] = FileCount{Covered: 79, Total: 100}
			},
			wantFail: []string{"internal/c/c.go", "79.00 %", "under the 80 % floor", "takes no new files"},
		},
		{
			name: "new file exactly at floor passes",
			edit: func(in *input) {
				in.files["internal/c/c.go"] = FileCount{Covered: 4, Total: 5}
			},
			passes: true,
		},
		{
			name: "listed file reached floor fails",
			edit: func(in *input) {
				in.files["internal/b/b.go"] = FileCount{Covered: 32, Total: 40}
				in.baseline = 9100 // global 91.2, no raise hint
			},
			wantFail: []string{"internal/b/b.go", "80.00 %", "remove it from scripts/coverage/go-legacy.tsv"},
		},
		{
			name: "listed file dropped fails",
			edit: func(in *input) {
				in.files["internal/b/b.go"] = FileCount{Covered: 19, Total: 40}
			},
			wantFail: []string{"internal/b/b.go", "47.50 %", "dropped below its recorded 50.0 %"},
		},
		{
			name: "listed file unchanged after code growth passes",
			edit: func(in *input) {
				// 50.00 % exactly: a recorded value is a floor, not a ceiling.
				in.files["internal/b/b.go"] = FileCount{Covered: 40, Total: 80}
				in.baseline = 8800 // global 88.46
			},
			passes: true,
		},
		{
			name: "listed file rose under floor is a notice",
			edit: func(in *input) {
				in.files["internal/b/b.go"] = FileCount{Covered: 28, Total: 40}
			},
			passes:     true,
			wantNotice: []string{"internal/b/b.go", "rose from 50.0 % to 70.00 %", "may be raised to 70.0"},
		},
		{
			name: "listed file not measured fails",
			edit: func(in *input) {
				delete(in.files, "internal/b/b.go")
				in.files["internal/a/a.go"] = FileCount{Covered: 900, Total: 1000}
			},
			wantFail: []string{"internal/b/b.go", "not measured", "remove it from scripts/coverage/go-legacy.tsv"},
		},
		{
			name: "file without statements is skipped",
			edit: func(in *input) {
				in.files["internal/c/types.go"] = FileCount{}
			},
			passes: true,
		},
		{
			name: "global below baseline fails",
			edit: func(in *input) {
				in.baseline = 9011 // measured 90.00, floor 90.01 after the tolerance
			},
			wantFail: []string{"global", "90.00 %", "below the baseline 90.11 %", "0.1"},
		},
		{
			name: "global within tolerance passes",
			edit: func(in *input) {
				in.baseline = 9010
			},
			passes: true,
		},
		{
			name: "raise suggested",
			edit: func(in *input) {
				in.baseline = 8950
			},
			passes:     true,
			wantNotice: []string{"global 90.00 %", "raise scripts/coverage/go-baseline.txt to 90.0"},
		},
		{
			name: "no raise under half a point",
			edit: func(in *input) {
				in.baseline = 8951
			},
			passes: true,
		},
		{
			name: "raise capped at target",
			edit: func(in *input) {
				in.files = map[string]FileCount{"internal/a/a.go": {Covered: 990, Total: 1000}}
				in.legacy = map[string]hundredths{}
				in.baseline = 9400
			},
			passes:     true,
			wantNotice: []string{"raise scripts/coverage/go-baseline.txt to 95.0"},
		},
		{
			name: "raise to target within half a point",
			edit: func(in *input) {
				in.files = map[string]FileCount{"internal/a/a.go": {Covered: 952, Total: 1000}}
				in.legacy = map[string]hundredths{}
				in.baseline = 9480
			},
			passes:     true,
			wantNotice: []string{"global 95.20 %", "to 95.0"},
		},
		{
			name: "no raise at target",
			edit: func(in *input) {
				in.files = map[string]FileCount{"internal/a/a.go": {Covered: 990, Total: 1000}}
				in.legacy = map[string]hundredths{}
				in.baseline = 9500
			},
			passes: true,
		},
		{
			name: "list grew warns",
			edit: func(in *input) {
				in.base = map[string]hundredths{}
			},
			passes:   true,
			wantWarn: []string{"internal/b/b.go", "not on main", "manual, reviewed edit"},
		},
		{
			name: "recorded value lowered warns",
			edit: func(in *input) {
				in.base = map[string]hundredths{"internal/b/b.go": 6000}
			},
			passes:   true,
			wantWarn: []string{"internal/b/b.go", "60.0 % on main", "50.0 % here"},
		},
		{
			name: "list unchanged against main is silent",
			edit: func(in *input) {
				in.base = map[string]hundredths{"internal/b/b.go": 5000, "internal/gone.go": 1000}
			},
			passes: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := base()
			tt.edit(&in)
			r := evaluate(in)

			if tt.passes && len(r.failures) != 0 {
				t.Fatalf("want pass, got failures %q", r.failures)
			}
			if !tt.passes && len(r.failures) == 0 {
				t.Fatalf("want a failure, got none (notices %q)", r.notices)
			}
			assertOneContains(t, "failure", r.failures, tt.wantFail)
			assertOneContains(t, "warning", r.warnings, tt.wantWarn)
			assertOneContains(t, "notice", r.notices, tt.wantNotice)
			if tt.wantWarn == nil && len(r.warnings) != 0 {
				t.Errorf("unexpected warnings %q", r.warnings)
			}
			if tt.wantNotice == nil && len(r.notices) != 0 {
				t.Errorf("unexpected notices %q", r.notices)
			}
		})
	}
}

// assertOneContains requires one message that contains every wanted part.
func assertOneContains(t *testing.T, kind string, got, parts []string) {
	t.Helper()
	if len(parts) == 0 {
		return
	}
	for _, msg := range got {
		ok := true
		for _, p := range parts {
			if !strings.Contains(msg, p) {
				ok = false
				break
			}
		}
		if ok {
			return
		}
	}
	t.Errorf("no %s contains all of %q; got %q", kind, parts, got)
}

func TestEvaluateTotals(t *testing.T) {
	r := evaluate(input{files: map[string]FileCount{
		"a.go": {Covered: 3, Total: 4},
		"b.go": {Covered: 1, Total: 6},
	}})
	if r.covered != 4 || r.total != 10 {
		t.Fatalf("totals = %d/%d, want 4/10", r.covered, r.total)
	}
}
