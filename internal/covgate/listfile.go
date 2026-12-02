package covgate

import (
	"bufio"
	"fmt"
	"io"
	"strings"
)

// contentLines yields the lines of r that are neither blank nor comments,
// with their 1-based line numbers.
func contentLines(r io.Reader, each func(n int, line string) error) error {
	sc := bufio.NewScanner(r)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if err := each(n, line); err != nil {
			return err
		}
	}
	return sc.Err()
}

// parseLegacy reads a legacy list: one "<percent>\t<file>" per line, '#'
// comments. An entry at or above the floor, or a file listed twice, is an
// error: neither can be meant.
func parseLegacy(r io.Reader) (map[string]hundredths, error) {
	out := map[string]hundredths{}
	err := contentLines(r, func(n int, line string) error {
		pct, path, ok := strings.Cut(line, "\t")
		path = strings.TrimSpace(path)
		if !ok || path == "" {
			return fmt.Errorf("line %d: want \"<percent><TAB><file>\"", n)
		}
		p, err := parsePercent(strings.TrimSpace(pct))
		if err != nil {
			return fmt.Errorf("line %d: %w", n, err)
		}
		if p >= fileFloor {
			return fmt.Errorf("line %d: %s is recorded at %s %%, at or above the floor; remove it", n, path, p)
		}
		if _, dup := out[path]; dup {
			return fmt.Errorf("line %d: %s is listed twice", n, path)
		}
		out[path] = p
		return nil
	})
	return out, err
}

// parseBaseline reads the one percentage of a baseline file.
func parseBaseline(r io.Reader) (hundredths, error) {
	var (
		value hundredths
		seen  bool
	)
	err := contentLines(r, func(n int, line string) error {
		if seen {
			return fmt.Errorf("line %d: a baseline holds one value", n)
		}
		p, err := parsePercent(line)
		if err != nil {
			return fmt.Errorf("line %d: %w", n, err)
		}
		if p > target {
			return fmt.Errorf("line %d: baseline %s %% is above the %s %% target", n, p, target)
		}
		value, seen = p, true
		return nil
	})
	if err == nil && !seen {
		err = fmt.Errorf("no baseline value")
	}
	return value, err
}

// writeLegacy writes every measured file under the floor, sorted, after
// header.
func writeLegacy(w io.Writer, header string, files map[string]FileCount) error {
	if _, err := io.WriteString(w, header); err != nil {
		return err
	}
	for _, path := range sortedKeys(files) {
		c := files[path]
		if c.Total == 0 || !c.below(fileFloor) {
			continue
		}
		if _, err := fmt.Fprintf(w, "%s\t%s\n", c.tenths(), path); err != nil {
			return err
		}
	}
	return nil
}

// writeBaseline writes the global value truncated to 0.1, capped at the
// target, after header.
func writeBaseline(w io.Writer, header string, files map[string]FileCount) error {
	var global FileCount
	for _, c := range files {
		global.Covered += c.Covered
		global.Total += c.Total
	}
	_, err := fmt.Fprintf(w, "%s%s\n", header, min(global.tenths(), target))
	return err
}
