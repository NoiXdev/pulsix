package covgate

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testModule = "github.com/noixdev/pulsix"

// fixture writes name=content files into a temp dir and returns the dir.
func fixture(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func run(t *testing.T, env map[string]string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = Main(args, &out, &errOut, func(k string) string { return env[k] })
	return code, out.String(), errOut.String()
}

// goProfile is internal/a/a.go at 9 of 10 statements and internal/b/b.go
// at 1 of 2, 10 of 12 (83.33 %) in all.
const goProfile = `mode: atomic
github.com/noixdev/pulsix/internal/a/a.go:1.1,2.2 9 3
github.com/noixdev/pulsix/internal/a/a.go:3.1,4.2 1 0
github.com/noixdev/pulsix/internal/b/b.go:1.1,2.2 1 1
github.com/noixdev/pulsix/internal/b/b.go:3.1,4.2 1 0
github.com/noixdev/pulsix/cmd/manager/main.go:1.1,2.2 50 0
`

func TestMainGoPasses(t *testing.T) {
	dir := fixture(t, map[string]string{
		"p.out":     goProfile,
		"excl.txt":  "pkg " + testModule + "/cmd/manager\n",
		"legacy":    "50.0\tinternal/b/b.go\n",
		"baseline":  "83.3\n",
		"main-list": "50.0\tinternal/b/b.go\n",
	})
	code, out, errOut := run(t, nil, "-side", "go", "-module", testModule,
		"-exclude", filepath.Join(dir, "excl.txt"),
		"-legacy", filepath.Join(dir, "legacy"), "-baseline", filepath.Join(dir, "baseline"),
		"-legacy-base", filepath.Join(dir, "main-list"),
		filepath.Join(dir, "p.out"))
	if code != 0 {
		t.Fatalf("code %d, stdout %s, stderr %s", code, out, errOut)
	}
	for _, want := range []string{"Go: 10 of 12 statements, 83.33 %", "baseline 83.3 %", "1 file on the legacy list", "coverage ratchet, Go: pass"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
}

func TestMainGoFailsAndAnnotates(t *testing.T) {
	dir := fixture(t, map[string]string{
		"p.out":    goProfile,
		"legacy":   "# none\n",
		"baseline": "80\n",
		"main":     "# none\n",
	})
	code, out, _ := run(t, map[string]string{"GITHUB_ACTIONS": "true"}, "-side", "go", "-module", testModule,
		"-legacy", filepath.Join(dir, "legacy"), "-baseline", filepath.Join(dir, "baseline"),
		filepath.Join(dir, "p.out"))
	if code != 1 {
		t.Fatalf("code %d, want 1:\n%s", code, out)
	}
	for _, want := range []string{
		"FAIL  internal/b/b.go at 50.00 % is under the 80 % floor",
		"FAIL  cmd/manager/main.go at 0.00 %", // no exclusions file: nothing excluded
		"::error title=coverage ratchet (Go)::internal/b/b.go",
		"coverage ratchet, Go: 3 failures", // b.go, main.go and the global value
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
}

func TestMainNoticesAndWarnings(t *testing.T) {
	dir := fixture(t, map[string]string{
		"p.out":    goProfile,
		"excl.txt": "pkg " + testModule + "/cmd/manager\n",
		"legacy":   "40\tinternal/b/b.go\n",
		"baseline": "80\n",
		"main":     "# empty on main\n",
	})
	code, out, _ := run(t, map[string]string{"GITHUB_ACTIONS": "true"}, "-side", "go", "-module", testModule,
		"-exclude", filepath.Join(dir, "excl.txt"),
		"-legacy", filepath.Join(dir, "legacy"), "-baseline", filepath.Join(dir, "baseline"),
		"-legacy-base", filepath.Join(dir, "main"),
		filepath.Join(dir, "p.out"))
	if code != 0 {
		t.Fatalf("code %d:\n%s", code, out)
	}
	for _, want := range []string{
		"NOTE  global 83.33 %: raise " + filepath.Join(dir, "baseline") + " to 83.3",
		"NOTE  internal/b/b.go rose from 40.0 %",
		"WARN  internal/b/b.go is on",
		"::warning title=coverage ratchet (Go)::internal/b/b.go is on",
		"::notice title=coverage ratchet (Go)::global 83.33 %",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
}

func TestMainSPA(t *testing.T) {
	dir := fixture(t, map[string]string{
		"web/coverage/coverage-summary.json": `{"total": {"statements": {"total": 1, "covered": 1}},
"` + "ROOT" + `/src/a.tsx": {"statements": {"total": 10, "covered": 3}}}`,
		"legacy":   "30.0\tsrc/a.tsx\n",
		"baseline": "30\n",
	})
	root := filepath.Join(dir, "web")
	summary := filepath.Join(root, "coverage", "coverage-summary.json")
	raw, err := os.ReadFile(summary)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(summary, bytes.ReplaceAll(raw, []byte("ROOT"), []byte(root)), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := run(t, nil, "-side", "spa", "-root", root,
		"-legacy", filepath.Join(dir, "legacy"), "-baseline", filepath.Join(dir, "baseline"), summary)
	if code != 0 || !strings.Contains(out, "SPA: 3 of 10 statements, 30.00 %") {
		t.Fatalf("code %d\n%s\n%s", code, out, errOut)
	}
}

func TestMainWritesSeeds(t *testing.T) {
	dir := fixture(t, map[string]string{
		"p.out":    goProfile,
		"excl.txt": "pkg " + testModule + "/cmd/manager\n",
	})
	list, baseline := filepath.Join(dir, "go-legacy.tsv"), filepath.Join(dir, "go-baseline.txt")
	code, out, errOut := run(t, nil, "-side", "go", "-module", testModule, "-exclude", filepath.Join(dir, "excl.txt"),
		"-write-legacy", list, "-write-baseline", baseline, filepath.Join(dir, "p.out"))
	if code != 0 {
		t.Fatalf("code %d\n%s\n%s", code, out, errOut)
	}
	gotList, _ := os.ReadFile(list)
	gotBase, _ := os.ReadFile(baseline)
	if !strings.HasSuffix(string(gotList), "\n50.0\tinternal/b/b.go\n") || !strings.HasPrefix(string(gotList), "# ") {
		t.Errorf("legacy list:\n%s", gotList)
	}
	if !strings.HasSuffix(string(gotBase), "\n83.3\n") || !strings.HasPrefix(string(gotBase), "# ") {
		t.Errorf("baseline:\n%s", gotBase)
	}
	if !strings.Contains(out, "wrote "+list) {
		t.Errorf("stdout: %s", out)
	}
}

func TestMainUsageErrors(t *testing.T) {
	dir := fixture(t, map[string]string{
		"p.out":    goProfile,
		"legacy":   "# none\n",
		"baseline": "80\n",
		"bad":      "nonsense\n",
		"s.json":   `{}`,
	})
	p := func(n string) string { return filepath.Join(dir, n) }
	tests := map[string][]string{
		"no side":            {"-legacy", p("legacy"), "-baseline", p("baseline"), p("p.out")},
		"unknown side":       {"-side", "rust", "-legacy", p("legacy"), "-baseline", p("baseline"), p("p.out")},
		"unknown flag":       {"-nope"},
		"no input":           {"-side", "go", "-module", testModule, "-legacy", p("legacy"), "-baseline", p("baseline")},
		"go without module":  {"-side", "go", "-legacy", p("legacy"), "-baseline", p("baseline"), p("p.out")},
		"spa two inputs":     {"-side", "spa", "-legacy", p("legacy"), "-baseline", p("baseline"), p("s.json"), p("s.json")},
		"no legacy":          {"-side", "go", "-module", testModule, "-baseline", p("baseline"), p("p.out")},
		"missing profile":    {"-side", "go", "-module", testModule, "-legacy", p("legacy"), "-baseline", p("baseline"), p("gone")},
		"bad profile":        {"-side", "go", "-module", testModule, "-legacy", p("legacy"), "-baseline", p("baseline"), p("bad")},
		"bad legacy":         {"-side", "go", "-module", testModule, "-legacy", p("bad"), "-baseline", p("baseline"), p("p.out")},
		"bad baseline":       {"-side", "go", "-module", testModule, "-legacy", p("legacy"), "-baseline", p("bad"), p("p.out")},
		"bad legacy base":    {"-side", "go", "-module", testModule, "-legacy", p("legacy"), "-baseline", p("baseline"), "-legacy-base", p("bad"), p("p.out")},
		"bad exclusions":     {"-side", "go", "-module", testModule, "-exclude", p("bad"), "-legacy", p("legacy"), "-baseline", p("baseline"), p("p.out")},
		"missing exclusions": {"-side", "go", "-module", testModule, "-exclude", p("gone"), "-legacy", p("legacy"), "-baseline", p("baseline"), p("p.out")},
		"bad summary":        {"-side", "spa", "-legacy", p("legacy"), "-baseline", p("baseline"), p("bad")},
		"write into nowhere": {"-side", "go", "-module", testModule, "-write-legacy", p("no/such/dir/l"), "-write-baseline", p("b"), p("p.out")},
		"write half":         {"-side", "go", "-module", testModule, "-write-legacy", p("l"), p("p.out")},
	}
	for name, args := range tests {
		code, out, errOut := run(t, nil, args...)
		if code != 2 {
			t.Errorf("%s: code %d, want 2\n%s%s", name, code, out, errOut)
		}
		if errOut == "" {
			t.Errorf("%s: no message on stderr", name)
		}
	}
}
