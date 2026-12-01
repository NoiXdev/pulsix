package publicweb

import (
	"sort"
	"strconv"
	"strings"
)

// PickLang chooses a page language from an Accept-Language header: of
// the supported languages, the one named with the highest quality (the
// earlier one on a tie); fallback when the header names none of them or
// cannot be read.
func PickLang(header, fallback string, supported ...string) string {
	type cand struct {
		l string
		q float64
	}
	var cands []cand
	for _, part := range strings.Split(header, ",") {
		tag, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		q := 1.0
		if v, ok := strings.CutPrefix(strings.TrimSpace(params), "q="); ok {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil {
				continue
			}
			q = f
		}
		if q <= 0 {
			continue
		}
		primary, _, _ := strings.Cut(strings.ToLower(tag), "-")
		for _, s := range supported {
			if primary == s {
				cands = append(cands, cand{s, q})
				break
			}
		}
	}
	if len(cands) == 0 {
		return fallback
	}
	sort.SliceStable(cands, func(a, b int) bool { return cands[a].q > cands[b].q })
	return cands[0].l
}
