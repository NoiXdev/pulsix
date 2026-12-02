package covgate

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// errUsage marks a usage or input problem (exit status 2), as opposed to a
// coverage failure (exit status 1).
var errUsage = errors.New("usage")

const legacyHeader = `# Files allowed under the 80 % per-file statement coverage floor
# (backlog 7.126): "<percent><TAB><file>", the value the file may not drop
# below. The list only shrinks. A file that reaches 80 % must leave it (CI
# fails until it does), a new file never belongs here, and adding or
# lowering an entry is a manual, reviewed edit. Checked and regenerated as
# described in scripts/coverage-gate.sh (Go) and scripts/coverage-spa.sh
# (SPA).
`

const baselineHeader = `# Global statement coverage floor (backlog 7.126). CI fails 0.1 points
# below it and prints the value to raise it to once the measurement is 0.5
# points above, or at 95. The target, and the highest value it takes, is 95. Checked
# and regenerated as described in scripts/coverage-gate.sh (Go) and
# scripts/coverage-spa.sh (SPA).
`

// options are the parsed command line.
type options struct {
	side, module, exclude, root  string
	legacy, baseline, legacyBase string
	writeLegacy, writeBaseline   string
	inputs                       []string
}

// Main runs the gate: exit status 0 when it passes (or the seeds were
// written), 1 when a coverage rule fails, 2 on a usage or input error.
func Main(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	opts, err := parseArgs(args, stderr)
	if err == nil {
		err = runGate(opts, stdout, getenv)
	}
	switch {
	case err == nil:
		return 0
	case errors.Is(err, errFailed):
		return 1
	default:
		_, _ = fmt.Fprintf(stderr, "covgate: %v\n", err)
		return 2
	}
}

var errFailed = errors.New("coverage rules failed")

func parseArgs(args []string, stderr io.Writer) (options, error) {
	var o options
	fs := flag.NewFlagSet("covgate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&o.side, "side", "", "go (inputs are -coverprofile files) or spa (input is vitest's coverage-summary.json)")
	fs.StringVar(&o.module, "module", "", "go: the module path the profiles name files by")
	fs.StringVar(&o.exclude, "exclude", "", "go: exclusions file written by scripts/coverage-gate.sh")
	fs.StringVar(&o.root, "root", ".", "spa: the web directory the summary's absolute paths are under")
	fs.StringVar(&o.legacy, "legacy", "", "the legacy list")
	fs.StringVar(&o.baseline, "baseline", "", "the baseline file")
	fs.StringVar(&o.legacyBase, "legacy-base", "", "main's copy of the legacy list, for the grow warning (optional)")
	fs.StringVar(&o.writeLegacy, "write-legacy", "", "write a fresh legacy list from the measurement instead of checking")
	fs.StringVar(&o.writeBaseline, "write-baseline", "", "write a fresh baseline from the measurement instead of checking")
	if err := fs.Parse(args); err != nil {
		return o, fmt.Errorf("%w: %v", errUsage, err)
	}
	o.inputs = fs.Args()

	writing := o.writeLegacy != "" || o.writeBaseline != ""
	switch {
	case o.side != "go" && o.side != "spa":
		return o, fmt.Errorf("%w: -side must be go or spa", errUsage)
	case len(o.inputs) == 0:
		return o, fmt.Errorf("%w: no coverage input given", errUsage)
	case o.side == "go" && o.module == "":
		return o, fmt.Errorf("%w: -side go needs -module", errUsage)
	case o.side == "spa" && len(o.inputs) != 1:
		return o, fmt.Errorf("%w: -side spa takes exactly one coverage-summary.json", errUsage)
	case writing && (o.writeLegacy == "" || o.writeBaseline == ""):
		return o, fmt.Errorf("%w: -write-legacy and -write-baseline go together", errUsage)
	case !writing && (o.legacy == "" || o.baseline == ""):
		return o, fmt.Errorf("%w: -legacy and -baseline are required", errUsage)
	}
	return o, nil
}

func runGate(o options, stdout io.Writer, getenv func(string) string) error {
	files, err := measure(o)
	if err != nil {
		return err
	}
	if o.writeLegacy != "" {
		return writeSeeds(o, files, stdout)
	}

	in := input{label: "Go", legacyPath: o.legacy, baselinePath: o.baseline, files: files}
	if o.side == "spa" {
		in.label = "SPA"
	}
	if err := readFile(o.legacy, func(r io.Reader) (err error) { in.legacy, err = parseLegacy(r); return }); err != nil {
		return err
	}
	if err := readFile(o.baseline, func(r io.Reader) (err error) { in.baseline, err = parseBaseline(r); return }); err != nil {
		return err
	}
	if o.legacyBase != "" {
		if err := readFile(o.legacyBase, func(r io.Reader) (err error) { in.base, err = parseLegacy(r); return }); err != nil {
			return err
		}
	}

	r := evaluate(in)
	printReport(stdout, in, r, getenv("GITHUB_ACTIONS") == "true")
	if len(r.failures) > 0 {
		return errFailed
	}
	return nil
}

// measure reads the side's inputs into per-file counts.
func measure(o options) (map[string]FileCount, error) {
	if o.side == "spa" {
		root, err := filepath.Abs(o.root)
		if err != nil {
			return nil, err
		}
		var files map[string]FileCount
		err = readFile(o.inputs[0], func(r io.Reader) (err error) { files, err = parseVitestSummary(r, root); return })
		return files, err
	}

	var ex exclusions
	if o.exclude != "" {
		if err := readFile(o.exclude, func(r io.Reader) (err error) { ex, err = parseExclusions(r); return }); err != nil {
			return nil, err
		}
	}
	readers := make([]io.Reader, 0, len(o.inputs))
	for _, p := range o.inputs {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		readers = append(readers, bytes.NewReader(b))
	}
	return parseGoProfiles(o.module, ex, readers...)
}

func readFile(path string, parse func(io.Reader) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if err := parse(f); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func writeSeeds(o options, files map[string]FileCount, stdout io.Writer) error {
	var list, base bytes.Buffer
	if err := writeLegacy(&list, legacyHeader, files); err != nil {
		return err
	}
	if err := writeBaseline(&base, baselineHeader, files); err != nil {
		return err
	}
	for path, content := range map[string][]byte{o.writeLegacy: list.Bytes(), o.writeBaseline: base.Bytes()} {
		if err := os.WriteFile(path, content, 0o644); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintf(stdout, "wrote %s and %s\n", o.writeLegacy, o.writeBaseline)
	return err
}

func printReport(w io.Writer, in input, r report, github bool) {
	global := FileCount{Covered: r.covered, Total: r.total}
	entries := "files"
	if len(in.legacy) == 1 {
		entries = "file"
	}
	_, _ = fmt.Fprintf(w, "coverage ratchet, %s: %d of %d statements, %s (baseline %s %%, tolerance %s, target %s %%); %d %s on the legacy list\n",
		in.label, r.covered, r.total, global, in.baseline, tolerance, target, len(in.legacy), entries)

	title := fmt.Sprintf("coverage ratchet (%s)", in.label)
	for _, group := range []struct {
		prefix, annotation string
		msgs               []string
	}{
		{"FAIL", "error", r.failures},
		{"WARN", "warning", r.warnings},
		{"NOTE", "notice", r.notices},
	} {
		for _, m := range group.msgs {
			_, _ = fmt.Fprintf(w, "%s  %s\n", group.prefix, m)
			if github {
				_, _ = fmt.Fprintf(w, "::%s title=%s::%s\n", group.annotation, title, m)
			}
		}
	}

	switch n := len(r.failures); n {
	case 0:
		_, _ = fmt.Fprintf(w, "coverage ratchet, %s: pass\n", in.label)
	case 1:
		_, _ = fmt.Fprintf(w, "coverage ratchet, %s: 1 failure\n", in.label)
	default:
		_, _ = fmt.Fprintf(w, "coverage ratchet, %s: %d failures\n", in.label, n)
	}
}
