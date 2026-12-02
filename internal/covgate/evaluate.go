package covgate

import (
	"fmt"
	"sort"
)

// input is one side's measurement against its checked-in files.
type input struct {
	label        string // "Go" or "SPA", for messages
	legacyPath   string // where the legacy list lives, for messages
	baselinePath string // where the baseline lives, for messages
	files        map[string]FileCount
	legacy       map[string]hundredths
	baseline     hundredths
	// base is main's legacy list, nil when it could not be read; it only
	// feeds warnings.
	base map[string]hundredths
}

// report is what evaluate found. Any failure fails the gate; warnings and
// notices never do.
type report struct {
	failures []string
	warnings []string
	notices  []string
	covered  int
	total    int
}

// evaluate applies the per-file floor, the legacy list and the global
// baseline (plan rulings R5-R10, R15).
func evaluate(in input) report {
	var r report

	for _, path := range sortedKeys(in.files) {
		c := in.files[path]
		r.covered += c.Covered
		r.total += c.Total
		if c.Total == 0 {
			continue
		}
		recorded, listed := in.legacy[path]
		switch {
		case !listed && c.below(fileFloor):
			r.failures = append(r.failures, fmt.Sprintf("%s at %s is under the 80 %% floor: add tests (the legacy list takes no new files)", path, c))
		case listed && !c.below(fileFloor):
			r.failures = append(r.failures, fmt.Sprintf("%s at %s reached the 80 %% floor: remove it from %s", path, c, in.legacyPath))
		case listed && c.below(recorded):
			r.failures = append(r.failures, fmt.Sprintf("%s at %s dropped below its recorded %s %% in %s", path, c, recorded, in.legacyPath))
		case listed && c.tenths() > recorded:
			r.notices = append(r.notices, fmt.Sprintf("%s rose from %s %% to %s; its entry in %s may be raised to %s", path, recorded, c, in.legacyPath, c.tenths()))
		}
	}

	for _, path := range sortedKeys(in.legacy) {
		if c, ok := in.files[path]; !ok || c.Total == 0 {
			r.failures = append(r.failures, fmt.Sprintf("%s is listed at %s %% but not measured (deleted, renamed, excluded or not built here): remove it from %s", path, in.legacy[path], in.legacyPath))
		}
	}

	global := FileCount{Covered: r.covered, Total: r.total}
	if r.total > 0 && global.below(in.baseline-tolerance) {
		r.failures = append(r.failures, fmt.Sprintf("global %s is below the baseline %s %% in %s (tolerance %s points)", global, in.baseline.twoPlaces(), in.baselinePath, tolerance))
	}
	// At 0.5 points above the baseline, or at the target when that is
	// closer: a measurement at 95 always lets the baseline reach 95.
	if in.baseline < target && r.total > 0 && !global.below(min(in.baseline+raiseStep, target)) {
		raise := min(global.tenths(), target)
		r.notices = append(r.notices, fmt.Sprintf("global %s: raise %s to %s", global, in.baselinePath, raise))
	}

	if in.base != nil {
		for _, path := range sortedKeys(in.legacy) {
			was, onMain := in.base[path]
			switch {
			case !onMain:
				r.warnings = append(r.warnings, fmt.Sprintf("%s is on %s but not on main's copy: adding a file is a manual, reviewed edit", path, in.legacyPath))
			case in.legacy[path] < was:
				r.warnings = append(r.warnings, fmt.Sprintf("%s is recorded at %s %% on main and %s %% here: lowering an entry is a manual, reviewed edit", path, was, in.legacy[path]))
			}
		}
	}
	return r
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
