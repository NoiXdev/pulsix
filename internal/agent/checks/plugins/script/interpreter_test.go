//go:build !windows

package script

import (
	"os"
	"path/filepath"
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
		interp, ok := shebang([]byte(tc.head))
		if interp != tc.interp || ok != tc.ok {
			t.Errorf("shebang(%q) = %q, %v; want %q, %v", tc.head, interp, ok, tc.interp, tc.ok)
		}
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

	files := map[string]error{brewBash: userOwned, "/usr/bin/env": nil, "/bin/sh": nil}
	for _, p := range append([]string{brew, env, rel, binary, missing, long, inner, outer}, chain...) {
		files[p] = nil
	}
	for _, tc := range []struct {
		desc, prog, want string
	}{
		{"homebrew interpreter", brew, brew + ": interpreter " + brewBash + ": its directory is owned by uid 501, not by root"},
		{"env passes; PATH does the rest", env, ""},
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
