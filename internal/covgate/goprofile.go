package covgate

import (
	"bufio"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
)

// exclusions is what scripts/coverage-gate.sh decided does not count: whole
// packages (cmd/..., test harnesses, wholly generated packages) and single
// generated files, all as import paths.
type exclusions struct {
	pkgs  map[string]bool
	files map[string]bool
}

// parseExclusions reads "pkg <import path>" and "file <import path>/<name>"
// lines, '#' comments.
func parseExclusions(r io.Reader) (exclusions, error) {
	ex := exclusions{pkgs: map[string]bool{}, files: map[string]bool{}}
	err := contentLines(r, func(n int, line string) error {
		kind, p, _ := strings.Cut(line, " ")
		p = strings.TrimSpace(p)
		if p == "" {
			return fmt.Errorf("line %d: want \"pkg|file <import path>\"", n)
		}
		switch kind {
		case "pkg":
			ex.pkgs[p] = true
		case "file":
			ex.files[p] = true
		default:
			return fmt.Errorf("line %d: unknown kind %q, want pkg or file", n, kind)
		}
		return nil
	})
	return ex, err
}

// excluded reports whether file (an import path plus file name) is out of
// the gate. A package is its own directory, not its sub-packages.
func (e exclusions) excluded(file string) bool {
	return e.files[file] || e.pkgs[path.Dir(file)]
}

// parseGoProfiles merges go test -coverprofile outputs into per-file
// statement counts keyed by the repository-relative path. A block that
// appears in several profiles counts as covered when any of them covered
// it (plan ruling R2).
func parseGoProfiles(module string, ex exclusions, profiles ...io.Reader) (map[string]FileCount, error) {
	type block struct {
		stmts   int
		covered bool
	}
	blocks := map[string]block{} // "<file>:<position>"
	for i, r := range profiles {
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		n := 0
		for sc.Scan() {
			n++
			line := sc.Text()
			if n == 1 {
				if !strings.HasPrefix(line, "mode: ") {
					return nil, fmt.Errorf("profile %d: first line %q is not a mode line", i+1, line)
				}
				continue
			}
			if line == "" {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) != 3 {
				return nil, fmt.Errorf("profile %d line %d: want \"<file>:<pos> <statements> <count>\"", i+1, n)
			}
			stmts, err := strconv.Atoi(fields[1])
			if err != nil {
				return nil, fmt.Errorf("profile %d line %d: statements: %w", i+1, n, err)
			}
			count, err := strconv.Atoi(fields[2])
			if err != nil {
				return nil, fmt.Errorf("profile %d line %d: count: %w", i+1, n, err)
			}
			key := fields[0]
			if strings.LastIndex(key, ":") < 0 {
				return nil, fmt.Errorf("profile %d line %d: no block position", i+1, n)
			}
			b, seen := blocks[key]
			if seen && b.stmts != stmts {
				return nil, fmt.Errorf("profile %d line %d: block %s has %d statements here and %d elsewhere; profiles from different builds", i+1, n, key, stmts, b.stmts)
			}
			blocks[key] = block{stmts: stmts, covered: b.covered || count > 0}
		}
		if err := sc.Err(); err != nil {
			return nil, fmt.Errorf("profile %d: %w", i+1, err)
		}
	}

	prefix := module + "/"
	out := map[string]FileCount{}
	for key, b := range blocks {
		file := key[:strings.LastIndex(key, ":")]
		if ex.excluded(file) {
			continue
		}
		rel, ok := strings.CutPrefix(file, prefix)
		if !ok {
			return nil, fmt.Errorf("%s is outside module %s", file, module)
		}
		c := out[rel]
		c.Total += b.stmts
		if b.covered {
			c.Covered += b.stmts
		}
		out[rel] = c
	}
	return out, nil
}
