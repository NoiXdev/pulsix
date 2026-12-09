//go:build windows

package script

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/noixdev/pulsix/internal/scriptargs"
)

// Backlog 3.135: the value rules (internal/scriptargs) against real
// Windows processes. Go builds one command line from argv
// (syscall.EscapeArg per argument); an .exe's C runtime splits it again,
// and Windows hands a .bat's line to cmd.exe, which splits it by its own
// rules. Each accepted value must arrive as one argument, unchanged, and a
// refused value must never start a process.

// requireGCCEnv, set to "1", turns a missing gcc from a skip into a
// failure: the agent-windows CI job sets it (its gcc also builds -race).
const requireGCCEnv = "PULSIX_TEST_REQUIRE_GCC"

// batchScript echoes its arguments: %n as cmd.exe passes it, %~n without
// the quotes around it, %* the whole rest of the line. %4 must be empty.
const batchScript = "@echo off\r\n" +
	"echo 1=[%1]\r\n" +
	"echo ~1=[%~1]\r\n" +
	"echo 2=[%2]\r\n" +
	"echo ~3=[%~3]\r\n" +
	"echo 4=[%4]\r\n" +
	"echo *=[%*]\r\n" +
	"exit /b 0\r\n"

// recordingRunner runs every argv with the real runner and keeps the argv
// and the output: no recorded run means no process was started.
type recordingRunner struct {
	inner runner
	runs  [][]string
	out   string
}

func (r *recordingRunner) Run(ctx context.Context, argv []string) (runResult, error) {
	r.runs = append(r.runs, slices.Clone(argv))
	res, err := r.inner.Run(ctx, argv)
	r.out += string(res.stdout)
	return res, err
}

// realRun runs command "x", [program, {v}, end, {v}] with v's rule the
// pattern .+ and nothing else allowed, with the value v through the plugin
// and the real runner: the value in the middle and as the last argument.
// The checker passes the program (the real one refuses a temp directory
// every user may write).
func realRun(t *testing.T, program, v string) ([]string, *recordingRunner) {
	t.Helper()
	anyText, err := scriptargs.PatternRule(`.+`, scriptargs.PatternOptions{})
	if err != nil {
		t.Fatal(err)
	}
	tmpl, err := scriptargs.NewTemplate([]string{program, "{v}", "end", "{v}"}, map[string]scriptargs.Param{"v": {Rule: anyText}})
	if err != nil {
		t.Fatal(err)
	}
	r := &recordingRunner{inner: newExecRunner()}
	checker := &fakeChecker{files: map[string]error{program: nil}}
	got := collect(t, newPlugin(r, checker), map[string]any{"commands": []any{"x"}, "args": []any{"x:v=" + v}},
		fakeCommands{templates: map[string]scriptargs.Template{"x": tmpl}})
	return got, r
}

// requireRan fails t unless the command ran once and exited 0.
func requireRan(t *testing.T, got []string, r *recordingRunner) {
	t.Helper()
	if len(r.runs) != 1 || len(got) == 0 || got[0] != `x script.status "ok"` {
		t.Fatalf("runs %q, observations %q; want one run that exited 0", r.runs, got)
	}
}

// requireRefused fails t unless the value was refused by the rules,
// naming the placeholder, and nothing ran.
func requireRefused(t *testing.T, got []string, r *recordingRunner) {
	t.Helper()
	if len(r.runs) != 0 {
		t.Fatalf("ran %q", r.runs)
	}
	if len(got) != 2 || got[0] != `x script.status "unknown"` || !strings.HasPrefix(got[1], `x script.output "argument \"v\" `) {
		t.Fatalf("observations %q, want the refusal of argument v", got)
	}
}

// outputLines splits a program's output into its lines, without CR.
func outputLines(out string) []string {
	lines := strings.Split(strings.TrimRight(out, "\r\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	return lines
}

// bracketed is line's text between "<key>=[" and a final "]".
func bracketed(t *testing.T, line, key string) string {
	t.Helper()
	rest, ok := strings.CutPrefix(line, key+"=[")
	if !ok || !strings.HasSuffix(rest, "]") {
		t.Fatalf("line %q, want %s=[…]", line, key)
	}
	return strings.TrimSuffix(rest, "]")
}

// The values both tables share: an .exe and a .bat get them unchanged.
var plainValues = []string{
	"plain",
	"a b",
	"  lead and trail  ",
	`C:\data\`,
	`C:\Program Files\App`,
	`a\b c\d`,
	"'single' `back` $x {y} [z] ~#@+:",
}

// The values every Windows program refuses by default: beyond printable
// ASCII (a fullwidth quote is '"' in the ANSI code page), and a leading
// '-' or '/'.
var refusedEverywhere = []string{"a\uff02b", "/c", "-x", "  /c"}

// TestRealBatchReceivesValues: a .bat sees every accepted value as one
// argument, unchanged as %~n (as %n and in %* with Go's quotes when it
// holds a space), and cmd.exe's metacharacters and delimiters, a trailing
// backslash after a space and the refusals of every program never start
// it.
func TestRealBatchReceivesValues(t *testing.T) {
	bat := filepath.Join(t.TempDir(), "args.bat")
	if err := os.WriteFile(bat, []byte(batchScript), 0o600); err != nil {
		t.Fatal(err)
	}
	accepted := append(slices.Clone(plainValues), "*.txt ?x")
	for _, v := range accepted {
		t.Run("accepts "+v, func(t *testing.T) {
			got, r := realRun(t, bat, v)
			requireRan(t, got, r)
			quoted := syscall.EscapeArg(v)
			want := []struct{ key, value string }{
				{"1", quoted}, {"~1", v}, {"2", "end"}, {"~3", v}, {"4", ""},
				{"*", quoted + " end " + quoted},
			}
			lines := outputLines(r.out)
			if len(lines) != len(want) {
				t.Fatalf("output %q, want %d lines", r.out, len(want))
			}
			for i, w := range want {
				g := bracketed(t, lines[i], w.key)
				if w.key == "*" {
					g = strings.TrimSpace(g)
				}
				if g != w.value {
					t.Errorf("%%%s = %q, want %q (output %q)", w.key, g, w.value, r.out)
				}
			}
		})
	}
	refused := []string{`a"b`, `"`, "%PATH%", "a^b", "a&b", "a|b", "<x>", "(x86)", "!x!", "a,b", "a;b", "a=b",
		`a b\`, `C:\Program Files\App\`, `a b\\`}
	for _, v := range append(refused, refusedEverywhere...) {
		t.Run("refuses "+v, func(t *testing.T) {
			got, r := realRun(t, bat, v)
			requireRefused(t, got, r)
		})
	}
}

// TestRealProgramReceivesValues: an .exe's C runtime parses every
// accepted value back unchanged, cmd.exe's metacharacters, quotes and
// backslashes before quotes included, and its ANSI command line is the
// one Go built. '*' and '?' are left out: a MinGW runtime may glob them,
// which is the program's own doing. The refusals of every program never
// start it.
func TestRealProgramReceivesValues(t *testing.T) {
	exe := buildPrintArgs(t)
	accepted := append(slices.Clone(plainValues),
		`a"b`, `"quoted"`, `a\"b`, `a\\"b`, `\"`, `a b\`, `a b\\`, `C:\Program Files\App\`,
		"%PATH%", "a^b", "a&b", "a|b", "<x>", "(x86)", "!x!", "a,b;c=d")
	for _, v := range accepted {
		t.Run("accepts "+v, func(t *testing.T) {
			got, r := realRun(t, exe, v)
			requireRan(t, got, r)
			lines := outputLines(r.out)
			if len(lines) != 5 {
				t.Fatalf("output %q, want 5 lines", r.out)
			}
			quoted := syscall.EscapeArg(v)
			if g, w := bracketed(t, lines[0], "cmdline"), syscall.EscapeArg(exe)+" "+quoted+" end "+quoted; g != w {
				t.Errorf("command line %q, want %q", g, w)
			}
			if lines[1] != "argc=4" {
				t.Fatalf("%s, want argc=4 (output %q)", lines[1], r.out)
			}
			for i, w := range []string{v, "end", v} {
				if g := bracketed(t, lines[2+i], "argv"); g != w {
					t.Errorf("argv[%d] = %q, want %q", i+1, g, w)
				}
			}
		})
	}
	for _, v := range refusedEverywhere {
		t.Run("refuses "+v, func(t *testing.T) {
			got, r := realRun(t, exe, v)
			requireRefused(t, got, r)
		})
	}
}

// buildPrintArgs compiles testdata/printargs.c with the gcc on PATH,
// statically (the command's PATH is System32 alone, without MinGW's
// DLLs), and returns the program. Without gcc it skips, or fails when
// requireGCCEnv is "1".
func buildPrintArgs(t *testing.T) string {
	t.Helper()
	gcc, err := exec.LookPath("gcc")
	if err != nil {
		if os.Getenv(requireGCCEnv) == "1" {
			t.Fatalf("%s=1 but no gcc on PATH: %v", requireGCCEnv, err)
		}
		t.Skipf("needs gcc on PATH: %v (set %s=1 to fail instead)", err, requireGCCEnv)
	}
	src, err := filepath.Abs(filepath.Join("testdata", "printargs.c"))
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(t.TempDir(), "printargs.exe")
	if out, err := exec.Command(gcc, "-static", "-o", exe, src).CombinedOutput(); err != nil { //nolint:gosec // the test's own source and output
		t.Fatalf("gcc: %v\n%s", err, out)
	}
	return exe
}
