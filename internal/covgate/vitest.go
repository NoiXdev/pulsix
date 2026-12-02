package covgate

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

// parseVitestSummary reads vitest's json-summary reporter output
// (coverage/coverage-summary.json): absolute file paths mapped to their
// totals, plus a "total" entry that is ignored, since the global value is
// summed from the files like on the Go side. Paths come back relative to
// root, the web directory, slash-separated.
func parseVitestSummary(r io.Reader, root string) (map[string]FileCount, error) {
	var raw map[string]struct {
		Statements struct {
			Total   int `json:"total"`
			Covered int `json:"covered"`
		} `json:"statements"`
	}
	if err := json.NewDecoder(r).Decode(&raw); err != nil {
		return nil, fmt.Errorf("coverage summary: %w", err)
	}
	out := map[string]FileCount{}
	for file, v := range raw {
		if file == "total" {
			continue
		}
		rel, err := filepath.Rel(root, file)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("coverage summary: %s is outside %s", file, root)
		}
		s := v.Statements
		if s.Covered < 0 || s.Total < s.Covered {
			return nil, fmt.Errorf("coverage summary: %s has %d of %d statements covered", file, s.Covered, s.Total)
		}
		out[filepath.ToSlash(rel)] = FileCount{Covered: s.Covered, Total: s.Total}
	}
	return out, nil
}
