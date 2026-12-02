// Package covgate is the per-file coverage floor and the global coverage
// ratchet (backlog 7.126): it reads measured per-file statement counts, a
// checked-in legacy list of files allowed under the floor and a checked-in
// global baseline, and reports what fails and what may be tightened.
//
// It only evaluates. Which files count (cmd/..., test harnesses, generated
// code) is decided by scripts/coverage-gate.sh for Go and by vitest.config.ts
// for the SPA; this package applies the list it is handed.
package covgate

import (
	"fmt"
	"strconv"
	"strings"
)

// FileCount is one file's statement totals.
type FileCount struct {
	Covered int
	Total   int
}

// hundredths is a percentage in hundredths of a point (80 % is 8000), so
// every comparison stays in integers.
type hundredths int

const (
	fileFloor  hundredths = 8000 // every file at or above 80 %
	target     hundredths = 9500 // the global goal; the ratchet stops here
	tolerance  hundredths = 10   // 0.1 points of measurement noise
	raiseStep  hundredths = 50   // suggest a raise at 0.5 points above
	maxPercent hundredths = 10000
)

// below reports whether c is under p, exactly: covered/total < p/10000.
func (c FileCount) below(p hundredths) bool {
	return int64(c.Covered)*10000 < int64(p)*int64(c.Total)
}

// tenths is c truncated to 0.1 points, the precision recorded values use.
// Truncation never records more than was measured.
func (c FileCount) tenths() hundredths {
	if c.Total == 0 {
		return 0
	}
	return hundredths(int64(c.Covered)*1000/int64(c.Total)) * 10
}

// String is c truncated to two decimals, for messages.
func (c FileCount) String() string {
	if c.Total == 0 {
		return "n/a"
	}
	return hundredths(int64(c.Covered)*10000/int64(c.Total)).twoPlaces() + " %"
}

// twoPlaces prints h with two decimals ("90.11").
func (h hundredths) twoPlaces() string {
	return fmt.Sprintf("%d.%02d", h/100, h%100)
}

// String prints h with one decimal, or two when the second one is not zero
// ("50.0", "90.11"), the way the list and baseline files spell it.
func (h hundredths) String() string {
	if h%10 == 0 {
		return fmt.Sprintf("%d.%d", h/100, (h%100)/10)
	}
	return h.twoPlaces()
}

// parsePercent reads "80", "80.5" or "80.55" (0 to 100, at most two
// decimals).
func parsePercent(s string) (hundredths, error) {
	whole, frac, hasFrac := strings.Cut(s, ".")
	if whole == "" || (hasFrac && (frac == "" || len(frac) > 2)) {
		return 0, fmt.Errorf("percentage %q: want digits with at most two decimals", s)
	}
	w, err := strconv.Atoi(whole)
	if err != nil || w < 0 || strings.HasPrefix(whole, "+") {
		return 0, fmt.Errorf("percentage %q: want digits with at most two decimals", s)
	}
	f := 0
	if hasFrac {
		for len(frac) < 2 {
			frac += "0"
		}
		f, err = strconv.Atoi(frac)
		if err != nil || f < 0 || strings.HasPrefix(frac, "+") {
			return 0, fmt.Errorf("percentage %q: want digits with at most two decimals", s)
		}
	}
	h := hundredths(w*100 + f)
	if h > maxPercent {
		return 0, fmt.Errorf("percentage %q is above 100", s)
	}
	return h, nil
}
