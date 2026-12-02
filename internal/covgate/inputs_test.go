package covgate

import (
	"bytes"
	"strings"
	"testing"
)

func TestParsePercent(t *testing.T) {
	tests := []struct {
		in      string
		want    hundredths
		wantErr bool
	}{
		{in: "80", want: 8000},
		{in: "80.5", want: 8050},
		{in: "80.55", want: 8055},
		{in: "0.05", want: 5},
		{in: "100", want: 10000},
		{in: "100.01", wantErr: true},
		{in: "80.555", wantErr: true},
		{in: "80.", wantErr: true},
		{in: ".5", wantErr: true},
		{in: "-1", wantErr: true},
		{in: "+1", wantErr: true},
		{in: "1.+5", wantErr: true},
		{in: "abc", wantErr: true},
		{in: "", wantErr: true},
	}
	for _, tt := range tests {
		got, err := parsePercent(tt.in)
		if tt.wantErr {
			if err == nil {
				t.Errorf("parsePercent(%q) = %d, want an error", tt.in, got)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("parsePercent(%q) = %d, %v; want %d", tt.in, got, err, tt.want)
		}
	}
}

func TestPercentStrings(t *testing.T) {
	if got := hundredths(5000).String(); got != "50.0" {
		t.Errorf("String(5000) = %q", got)
	}
	if got := hundredths(9011).String(); got != "90.11" {
		t.Errorf("String(9011) = %q", got)
	}
	if got := hundredths(5).String(); got != "0.05" {
		t.Errorf("String(5) = %q", got)
	}
	if got := (FileCount{Covered: 2, Total: 3}).String(); got != "66.66 %" {
		t.Errorf("FileCount String = %q", got)
	}
	if got := (FileCount{}).String(); got != "n/a" {
		t.Errorf("empty FileCount String = %q", got)
	}
	if got := (FileCount{Covered: 2, Total: 3}).tenths(); got != 6660 {
		t.Errorf("tenths = %d", got)
	}
	if got := (FileCount{}).tenths(); got != 0 {
		t.Errorf("empty tenths = %d", got)
	}
}

func TestParseLegacy(t *testing.T) {
	good := "# header\n\n50.0\tinternal/b/b.go\n7.5\tinternal/a/a.go\n"
	got, err := parseLegacy(strings.NewReader(good))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["internal/b/b.go"] != 5000 || got["internal/a/a.go"] != 750 {
		t.Fatalf("parseLegacy = %v", got)
	}

	for name, in := range map[string]string{
		"duplicate":      "50\ta.go\n60\ta.go\n",
		"at the floor":   "80.0\ta.go\n",
		"no tab":         "50 a.go\n",
		"bad percentage": "x\ta.go\n",
		"empty path":     "50\t\n",
	} {
		if _, err := parseLegacy(strings.NewReader(in)); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestParseBaseline(t *testing.T) {
	got, err := parseBaseline(strings.NewReader("# the floor\n\n90.6\n"))
	if err != nil || got != 9060 {
		t.Fatalf("parseBaseline = %d, %v", got, err)
	}
	for name, in := range map[string]string{
		"above target": "95.1\n",
		"empty":        "# nothing\n",
		"two values":   "90\n91\n",
		"garbage":      "ninety\n",
	} {
		if _, err := parseBaseline(strings.NewReader(in)); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestWriteSeeds(t *testing.T) {
	files := map[string]FileCount{
		"z.go":     {Covered: 1, Total: 3},
		"a.go":     {Covered: 799, Total: 1000},
		"ok.go":    {Covered: 8, Total: 10},
		"empty.go": {},
	}
	var list bytes.Buffer
	if err := writeLegacy(&list, "# head\n", files); err != nil {
		t.Fatal(err)
	}
	want := "# head\n79.9\ta.go\n33.3\tz.go\n"
	if list.String() != want {
		t.Fatalf("writeLegacy =\n%s\nwant\n%s", list.String(), want)
	}
	back, err := parseLegacy(&list)
	if err != nil || back["a.go"] != 7990 {
		t.Fatalf("round trip = %v, %v", back, err)
	}

	var baseline bytes.Buffer
	if err := writeBaseline(&baseline, "# head\n", files); err != nil {
		t.Fatal(err)
	}
	// 808 of 1013 = 79.76 %, truncated to 79.7.
	if baseline.String() != "# head\n79.7\n" {
		t.Fatalf("writeBaseline = %q", baseline.String())
	}

	var capped bytes.Buffer
	if err := writeBaseline(&capped, "", map[string]FileCount{"a.go": {Covered: 99, Total: 100}}); err != nil {
		t.Fatal(err)
	}
	if capped.String() != "95.0\n" {
		t.Fatalf("writeBaseline above the target = %q, want 95.0", capped.String())
	}
}

func TestParseExclusions(t *testing.T) {
	ex, err := parseExclusions(strings.NewReader("# made by coverage-gate.sh\npkg m/cmd/agent\nfile m/internal/db/gen/models.go\n\n"))
	if err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]bool{
		"m/cmd/agent/main.go":               true,
		"m/cmd/agent/sub/x.go":              false, // a sub-package is its own package
		"m/internal/db/gen/models.go":       true,
		"m/internal/db/gen/hand_written.go": false,
		"m/internal/api/x.go":               false,
	} {
		if got := ex.excluded(file); got != want {
			t.Errorf("excluded(%q) = %v, want %v", file, got, want)
		}
	}
	if _, err := parseExclusions(strings.NewReader("dir m/x\n")); err == nil {
		t.Error("unknown kind: want an error")
	}
	if _, err := parseExclusions(strings.NewReader("pkg\n")); err == nil {
		t.Error("missing path: want an error")
	}
}

func TestParseGoProfiles(t *testing.T) {
	const mod = "github.com/noixdev/pulsix"
	api := `mode: atomic
github.com/noixdev/pulsix/internal/api/x.go:10.2,12.3 2 1
github.com/noixdev/pulsix/internal/api/x.go:13.2,14.3 3 0
github.com/noixdev/pulsix/cmd/manager/main.go:5.2,6.3 4 0
github.com/noixdev/pulsix/internal/db/gen/q.go:5.2,6.3 4 0
`
	// The same x.go blocks once more, as a second profile that covered the
	// block the first one missed: covered in any profile counts as covered.
	rest := `mode: atomic
github.com/noixdev/pulsix/internal/api/x.go:13.2,14.3 3 7
github.com/noixdev/pulsix/internal/api/x.go:10.2,12.3 2 0
github.com/noixdev/pulsix/internal/jobs/y.go:1.1,2.2 5 0
github.com/noixdev/pulsix/internal/jobs/y.go:3.1,4.2 0 0
`
	ex, err := parseExclusions(strings.NewReader("pkg " + mod + "/cmd/manager\nfile " + mod + "/internal/db/gen/q.go\n"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseGoProfiles(mod, ex, strings.NewReader(api), strings.NewReader(rest))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]FileCount{
		"internal/api/x.go":  {Covered: 5, Total: 5},
		"internal/jobs/y.go": {Covered: 0, Total: 5},
	}
	if len(got) != len(want) {
		t.Fatalf("parseGoProfiles = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %+v, want %+v", k, got[k], v)
		}
	}

	for name, in := range map[string]string{
		"no mode line":      "github.com/noixdev/pulsix/a.go:1.1,2.2 1 1\n",
		"short line":        "mode: set\ngithub.com/noixdev/pulsix/a.go:1.1,2.2 1\n",
		"bad count":         "mode: set\ngithub.com/noixdev/pulsix/a.go:1.1,2.2 1 x\n",
		"bad statements":    "mode: set\ngithub.com/noixdev/pulsix/a.go:1.1,2.2 x 1\n",
		"no position":       "mode: set\ngithub.com/noixdev/pulsix/a.go 1 1\n",
		"other module":      "mode: set\nexample.com/other/a.go:1.1,2.2 1 1\n",
		"statements differ": "mode: set\ngithub.com/noixdev/pulsix/a.go:1.1,2.2 1 1\ngithub.com/noixdev/pulsix/a.go:1.1,2.2 2 1\n",
	} {
		if _, err := parseGoProfiles(mod, exclusions{}, strings.NewReader(in)); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestParseVitestSummary(t *testing.T) {
	summary := `{
	"total": {"statements": {"total": 30, "covered": 20, "skipped": 0, "pct": 66.66}},
	"/runner/work/pulsix/web/src/a.tsx": {"statements": {"total": 10, "covered": 10, "skipped": 0, "pct": 100}},
	"/runner/work/pulsix/web/src/b/c.ts": {"statements": {"total": 20, "covered": 10, "skipped": 0, "pct": 50}}
}`
	got, err := parseVitestSummary(strings.NewReader(summary), "/runner/work/pulsix/web")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["src/a.tsx"] != (FileCount{Covered: 10, Total: 10}) || got["src/b/c.ts"] != (FileCount{Covered: 10, Total: 20}) {
		t.Fatalf("parseVitestSummary = %v", got)
	}

	if _, err := parseVitestSummary(strings.NewReader(`{"/elsewhere/src/a.ts": {"statements": {"total": 1, "covered": 1}}}`), "/runner/work/pulsix/web"); err == nil {
		t.Error("a file outside the root: want an error")
	}
	if _, err := parseVitestSummary(strings.NewReader(`not json`), "/r"); err == nil {
		t.Error("broken JSON: want an error")
	}
	if _, err := parseVitestSummary(strings.NewReader(`{"/r/a.ts": {"statements": {"total": 1, "covered": 2}}}`), "/r"); err == nil {
		t.Error("covered above total: want an error")
	}
}
