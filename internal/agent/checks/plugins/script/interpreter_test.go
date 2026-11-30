//go:build !windows

package script

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestShebang(t *testing.T) {
	for _, tc := range []struct {
		head   string
		interp string
		ok     bool
	}{
		{"#!/bin/sh\necho hi\n", "/bin/sh", true},
		{"#! /bin/bash -e\n", "/bin/bash", true},
		{"#!\t/usr/bin/env python3\n", "/usr/bin/env", true},
		{"#!/bin/sh", "/bin/sh", true},
		{"#!/bin/sh\r\n", "/bin/sh\r", true}, // the kernel keeps the CR, so must the check
		{"#!bash\n", "bash", true},
		{"#!\n", "", false},
		{"#!   \n", "", false},
		{"\x7fELF\x02\x01", "", false},
		{"", "", false},
		{"# !/bin/sh\n", "", false},
		{"#!" + strings.Repeat("x", 300), "", true}, // runs to the end of the head: too long to vet
	} {
		interp, _, ok := shebangLine([]byte(tc.head))
		if interp != tc.interp || ok != tc.ok {
			t.Errorf("shebangLine(%q) = %q, %v; want %q, %v", tc.head, interp, ok, tc.interp, tc.ok)
		}
	}
	if _, args, _ := shebangLine([]byte("#!/usr/bin/env  -S python3 -u\nprint(1)\n")); !slices.Equal(args, []string{"-S", "python3", "-u"}) {
		t.Errorf("args = %q", args)
	}
}

// script writes an executable file holding body into dir and returns its
// path.
func script(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestInterpreterCheckedAsRoot: as root, a script's #! interpreter must
// pass the same file checker as the program, through a chain of
// interpreters; not as root, it is not looked at.
func TestInterpreterCheckedAsRoot(t *testing.T) {
	dir := t.TempDir()
	const brewBash = "/opt/homebrew/bin/bash"
	userOwned := refuse("its directory is owned by uid 501, not by root")
	brew := script(t, dir, "brew", "#!"+brewBash+"\n")
	env := script(t, dir, "env", "#!/usr/bin/env python3\nprint(1)\n")
	rel := script(t, dir, "rel", "#!bash\n")
	binary := script(t, dir, "binary", "\x7fELF\x02\x01\x01")
	missing := script(t, dir, "missing", "#!/usr/bin/nothing-here\n")
	long := script(t, dir, "long", "#!/"+strings.Repeat("x", 300)+"\n")
	// nested: outer runs through inner, whose own interpreter is Homebrew's.
	inner := script(t, dir, "inner", "#!"+brewBash+"\n")
	outer := script(t, dir, "outer", "#!"+inner+" -x\n")
	// deep: a chain of five interpreters, one more than is followed.
	deep := script(t, dir, "deep0", "#!/bin/sh\n")
	chain := []string{deep}
	for i := 1; i <= maxInterpreters; i++ {
		deep = script(t, dir, "deep"+strconv.Itoa(i), "#!"+deep+"\n")
		chain = append(chain, deep)
	}

	// env's command is looked up on the command PATH: a directory holding
	// a python3 the checker passes.
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	python := script(t, bin, "python3", "\x7fELF")
	files := map[string]error{brewBash: userOwned, "/usr/bin/env": nil, "/bin/sh": nil, python: nil}
	for _, p := range append([]string{brew, env, rel, binary, missing, long, inner, outer}, chain...) {
		files[p] = nil
	}
	for _, tc := range []struct {
		desc, prog, want string
	}{
		{"homebrew interpreter", brew, brew + ": interpreter " + brewBash + ": its directory is owned by uid 501, not by root"},
		{"env and the command it finds pass", env, ""},
		{"relative interpreter", rel, rel + ": interpreter bash is not an absolute path"},
		{"no #! line", binary, ""},
		{"missing interpreter", missing, missing + ": interpreter /usr/bin/nothing-here: " + errNotFile.Error()},
		{"interpreter too long to vet", long, long + ": its #! line is too long to check"},
		{"nested interpreter", outer, outer + ": interpreter " + brewBash + ": its directory is owned by uid 501, not by root"},
		{"too many interpreters", deep, deep + ": more than 4 interpreters"},
		{"four interpreters", chain[maxInterpreters-1], ""},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			p := newPlugin(exitedWith(0, ""), &fakeChecker{files: files})
			p.interpreters = true
			p.commandPath = func() string { return bin }
			if got := p.checkFiles([]string{tc.prog}); got != tc.want {
				t.Fatalf("checkFiles = %q, want %q", got, tc.want)
			}
			// Not as root, nothing beyond the program is looked at.
			p.interpreters = false
			if got := p.checkFiles([]string{tc.prog}); got != "" {
				t.Fatalf("not as root: checkFiles = %q, want it passed", got)
			}
		})
	}
}

// TestInterpreterUnreadableProgram: a program the agent cannot read
// cannot have its interpreter checked, so it does not run.
func TestInterpreterUnreadableProgram(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	p := newPlugin(exitedWith(0, ""), &fakeChecker{files: map[string]error{gone: nil}})
	p.interpreters = true
	if got, want := p.checkFiles([]string{gone}), gone+": its interpreter could not be checked"; got != want {
		t.Fatalf("checkFiles = %q, want %q", got, want)
	}
}

// TestEnvCommand: the command env runs, from its arguments; options and
// a PATH assignment are not followed.
func TestEnvCommand(t *testing.T) {
	for _, tc := range []struct {
		args []string
		name string
		at   int
		ok   bool
	}{
		{[]string{"python3"}, "python3", 0, true},
		{[]string{"python3", "-u", "/x.py"}, "python3", 0, true},
		{[]string{"FOO=1", "LANG=C", "node"}, "node", 2, true},
		{[]string{"--", "node"}, "node", 1, true},
		{nil, "", 0, true},
		{[]string{"FOO=1"}, "", 0, true},
		{[]string{"-S", "python3 -u"}, "", 0, false},
		{[]string{"-i", "node"}, "", 0, false},
		{[]string{"-P", "/opt/bin", "node"}, "", 0, false},
		{[]string{"--split-string=node"}, "", 0, false},
		{[]string{"PATH=/home/u/bin", "node"}, "", 0, false},
	} {
		name, at, ok := envCommand(tc.args)
		if name != tc.name || ok != tc.ok || (ok && name != "" && at != tc.at) {
			t.Errorf("envCommand(%q) = %q, %d, %v; want %q, %d, %v", tc.args, name, at, ok, tc.name, tc.at, tc.ok)
		}
	}
}

// TestEnvNameCheckedAsRoot: as root, the command env finds on the
// command's PATH, from a #!/usr/bin/env line or a program that is env
// itself, must pass the checker like an interpreter; a PATH directory
// that passed says nothing about the file in it (a link from a root-owned
// /usr/local/bin into a user's application).
func TestEnvNameCheckedAsRoot(t *testing.T) {
	if _, err := os.Stat("/usr/bin/env"); err != nil {
		t.Skip("no /usr/bin/env here")
	}
	dir := t.TempDir()
	bin1, bin2 := filepath.Join(dir, "bin1"), filepath.Join(dir, "bin2")
	for _, d := range []string{bin1, bin2} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	userOwned := refuse("owned by uid 501, not by root")
	intoUserApp := refuse("a directory on its way is owned by uid 501, not by root")
	node := script(t, bin1, "node", "\x7fELF")
	docker := script(t, bin1, "docker", "\x7fELF")
	python := script(t, bin1, "python3", "\x7fELF")
	wrapped := script(t, bin1, "wrapped", "#!/opt/homebrew/bin/bash\n")
	// shadow: an earlier PATH entry links to a user's file that is not
	// executable. execvp would skip it for the safe twin later on the
	// PATH, but the user can make it executable after the check: the
	// first entry found decides, never a later one (fix round 2, N1).
	userFile := filepath.Join(dir, "user-tool")
	if err := os.WriteFile(userFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	shadow1 := filepath.Join(bin1, "shadow")
	if err := os.Symlink(userFile, shadow1); err != nil {
		t.Fatal(err)
	}
	shadow2 := script(t, bin2, "shadow", "\x7fELF")
	// noexec: an earlier root-only file without an execute bit; env would
	// run the later one, which was never checked.
	noexec1 := filepath.Join(bin1, "noexec")
	if err := os.WriteFile(noexec1, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	noexec2 := script(t, bin2, "noexec", "\x7fELF")
	// subdir: an earlier entry that is a directory.
	subdir1 := filepath.Join(bin1, "subdir")
	if err := os.Mkdir(subdir1, 0o755); err != nil {
		t.Fatal(err)
	}
	subdir2 := script(t, bin2, "subdir", "\x7fELF")
	later := script(t, bin2, "later", "\x7fELF")
	files := map[string]error{
		"/usr/bin/env": nil, "/opt/homebrew/bin/bash": userOwned, "/opt/homebrew/bin/node": userOwned,
		node: userOwned, docker: intoUserApp, python: nil, wrapped: nil,
		shadow1: intoUserApp, shadow2: nil, noexec1: nil, noexec2: nil, subdir2: nil, later: nil,
	}
	scripts := map[string]string{}
	for name, line := range map[string]string{
		"node": "/usr/bin/env node", "python": "/usr/bin/env python3", "assign": "/usr/bin/env FOO=1 python3",
		"split": "/usr/bin/env -S python3 -u", "path": "/usr/bin/env PATH=/tmp python3", "missing": "/usr/bin/env nothing-here",
		"bare": "/usr/bin/env", "abs": "/usr/bin/env /opt/homebrew/bin/node", "rel": "/usr/bin/env bin/node",
		"wrapped": "/usr/bin/env wrapped", "shadow": "/usr/bin/env shadow", "noexec": "/usr/bin/env noexec",
		"subdir": "/usr/bin/env subdir", "later": "/usr/bin/env later",
	} {
		scripts[name] = script(t, dir, name, "#!"+line+"\n")
		files[scripts[name]] = nil
	}
	envRuns := func(s, p, reason string) string { return s + ": env runs " + p + ": " + reason }
	for _, tc := range []struct {
		desc  string
		argv  []string
		names []string
		want  string
	}{
		{"#! env, user-owned name", []string{scripts["node"]}, nil, envRuns(scripts["node"], node, "owned by uid 501, not by root")},
		{"#! env, safe name", []string{scripts["python"]}, nil, ""},
		{"#! env with an assignment", []string{scripts["assign"]}, nil, ""},
		{"#! env -S", []string{scripts["split"]}, nil, scripts["split"] + ": env options are not followed"},
		{"#! env PATH=", []string{scripts["path"]}, nil, scripts["path"] + ": env with a PATH assignment is not followed"},
		{"#! env, name not on the PATH", []string{scripts["missing"]}, nil, scripts["missing"] + ": env finds no nothing-here on the command PATH"},
		{"#! env alone", []string{scripts["bare"]}, nil, ""},
		{"#! env, absolute name", []string{scripts["abs"]}, nil, envRuns(scripts["abs"], "/opt/homebrew/bin/node", "owned by uid 501, not by root")},
		{"#! env, relative name with a slash", []string{scripts["rel"]}, nil, scripts["rel"] + ": env runs bin/node, which is not an absolute path"},
		{"#! env, name is a script with a user interpreter", []string{scripts["wrapped"]}, nil, scripts["wrapped"] + ": interpreter /opt/homebrew/bin/bash: owned by uid 501, not by root"},
		{"#! env, an earlier link to a user's file is not skipped", []string{scripts["shadow"]}, nil, envRuns(scripts["shadow"], shadow1, "a directory on its way is owned by uid 501, not by root")},
		{"#! env, an earlier non-executable file is not skipped", []string{scripts["noexec"]}, nil, scripts["noexec"] + ": env would pass over " + noexec1 + ", which is not executable"},
		{"#! env, an earlier directory is not skipped", []string{scripts["subdir"]}, nil, envRuns(scripts["subdir"], subdir1, errNotFile.Error())},
		{"#! env, a name only in a later directory", []string{scripts["later"]}, nil, ""},
		{"program env, link into a user app", []string{"/usr/bin/env", "docker", "ps"}, nil, envRuns("/usr/bin/env", docker, "a directory on its way is owned by uid 501, not by root")},
		{"program env, safe", []string{"/usr/bin/env", "python3", "/etc/x.py"}, nil, ""},
		{"program env, bound name", []string{"/usr/bin/env", "node"}, []string{"", "tool"}, valueRefused("tool")},
		{"program env, bound name not found", []string{"/usr/bin/env", "nothing-here"}, []string{"", "tool"}, valueRefused("tool")},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			p := newPlugin(exitedWith(0, ""), &fakeChecker{files: files})
			p.interpreters = true
			p.commandPath = func() string { return bin1 + ":" + bin2 }
			if got := p.checkFilesNamed(tc.argv, tc.names); got != tc.want {
				t.Fatalf("checkFiles = %q, want %q", got, tc.want)
			}
			p.interpreters = false
			if got := p.checkFilesNamed(tc.argv, tc.names); got != "" {
				t.Fatalf("not as root: checkFiles = %q, want it passed", got)
			}
		})
	}
}
