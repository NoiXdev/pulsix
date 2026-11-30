package script

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	// maxInterpreters bounds the #! chain followed: a script whose
	// interpreter is a script, and so on (Linux allows a few levels,
	// macOS none).
	maxInterpreters = 4
	// headMax is how much of a file the kernel reads for its #! line
	// (Linux's BINPRM_BUF_SIZE).
	headMax = 256

	textUncheckedInterpreter = "its interpreter could not be checked"

	// labelEnv starts a refusal of the command env runs.
	labelEnv = "env runs "
)

// checkInterpreters checks, as root (backlog 7.125), what the kernel and
// env run on behalf of argv's program, a program that passed the checker,
// with the same checker, up to maxInterpreters deep:
//
//   - its #! interpreter, and that interpreter's own. The program's
//     directory being safe says nothing about the interpreter's: a script
//     that starts with #!/opt/homebrew/bin/bash runs a file its Homebrew
//     user may replace. The #! line cannot change before the run: the
//     file holding it passed the checker.
//   - the command env runs, when a program in the chain is env (named
//     "env" and no script): from #!/usr/bin/env name, or argv itself
//     (/usr/bin/env name …). The name is looked up on the command's PATH
//     (commandPath); the first entry found decides and must be an
//     executable regular file that passes (lookCommand): a PATH directory
//     that passed says nothing about the file in it, which may be a link
//     into a user's application (/usr/local/bin/docker). env options and
//     a PATH assignment, which change that lookup, are refused.
//
// Commands a script runs by name from its body are left to its author:
// the script is root's. names are argv's placeholder names: a bound value
// env would run is refused as valueRefused, never echoed. It returns why
// the program is refused, or "".
func (p *scriptPlugin) checkInterpreters(argv, names []string) string {
	prog := argv[0]
	file, args, argNames := prog, argv[1:], after(names, 0)
	hidden := "" // the placeholder whose bound value chose the chain
	for depth := 0; ; depth++ {
		interp, line, has, err := readShebang(file)
		if err != nil {
			return prog + ": " + textUncheckedInterpreter
		}
		var next, label string
		switch {
		case has && interp == "":
			return prog + ": its #! line is too long to check"
		case has && !filepath.IsAbs(interp):
			return prog + ": interpreter " + interp + " is not an absolute path"
		case has:
			next, label = interp, "interpreter "
			args, argNames = line, nil
		case filepath.Base(file) == "env":
			name, at, ok := envCommand(args)
			switch {
			case !ok && hasPathAssignment(args):
				return prog + ": env with a PATH assignment is not followed"
			case !ok:
				return prog + ": env options are not followed"
			case name == "":
				return "" // env runs nothing
			}
			if at < len(argNames) && argNames[at] != "" {
				hidden = argNames[at]
			}
			resolved, found := lookCommand(p.path(), name)
			switch {
			case !found && hidden != "":
				return valueRefused(hidden)
			case !found && strings.Contains(name, "/"):
				return prog + ": env runs " + name + ", which is not an absolute path"
			case !found:
				return prog + ": env finds no " + name + " on the command PATH"
			}
			next, label = resolved, labelEnv
			args, argNames = args[at+1:], after(argNames, at)
		default:
			return ""
		}
		if depth == maxInterpreters {
			return prog + ": more than " + strconv.Itoa(maxInterpreters) + " interpreters"
		}
		refusal := p.checkNext(prog, next, label)
		if refusal == "" && label == labelEnv && !runnable(next) {
			refusal = prog + ": env would pass over " + next + ", which is not executable"
		}
		if refusal != "" {
			if hidden != "" {
				return valueRefused(hidden)
			}
			return refusal
		}
		file = next
	}
}

// checkNext checks next, what prog's chain runs, and words a refusal:
// "<prog>: <label><next>: <reason>".
func (p *scriptPlugin) checkNext(prog, next, label string) string {
	err := p.check.Check(next, formExact)
	if err == nil {
		return ""
	}
	if reason, ok := refusalReason(err); ok {
		return prog + ": " + label + next + ": " + reason
	}
	if errors.Is(err, errNotFile) {
		return prog + ": " + label + next + ": " + errNotFile.Error()
	}
	return prog + ": " + textUncheckedInterpreter
}

// path is the command PATH env searches (commandPath); unixPath when the
// plugin was built without one.
func (p *scriptPlugin) path() string {
	if p.commandPath == nil {
		return unixPath
	}
	return p.commandPath()
}

// after is the names after index i, nil when there are none.
func after(names []string, i int) []string {
	if i+1 > len(names) {
		return nil
	}
	return names[i+1:]
}

// envCommand is the command env runs given args: the first argument that
// is neither an assignment (NAME=value) nor "--" ending the options, and
// its index; "" when env runs nothing. ok is false for an option (-S,
// -i, -P, -u … change what is run or where it is looked up, and their
// spellings differ between env implementations) and for a PATH
// assignment, which moves the lookup.
func envCommand(args []string) (name string, at int, ok bool) {
	for i, a := range args {
		switch {
		case a == "--":
			if i+1 < len(args) {
				return args[i+1], i + 1, true
			}
			return "", 0, true
		case strings.HasPrefix(a, "-"):
			return "", 0, false
		case strings.HasPrefix(a, "PATH="):
			return "", 0, false
		case strings.Contains(a, "="):
			continue
		default:
			return a, i, true
		}
	}
	return "", 0, true
}

// hasPathAssignment reports whether args set PATH before the command.
func hasPathAssignment(args []string) bool {
	for _, a := range args {
		if strings.HasPrefix(a, "PATH=") {
			return true
		}
		if !strings.Contains(a, "=") {
			return false
		}
	}
	return false
}

// lookCommand finds name on path for the check: a name with a slash is
// taken as it is (an absolute one only), else the first directory of path
// holding any entry by that name (lstat: a link, dangling or not, a
// directory, a file without an execute bit). execvp would pass over some
// of those for a later directory, but the check never does (fix round 2,
// N1): the entry found is checked, and must be an executable regular file
// (runnable), so env runs exactly what was checked. An entry that cannot
// be looked up is taken too, and the check fails on it.
func lookCommand(path, name string) (string, bool) {
	if strings.Contains(name, "/") {
		return name, filepath.IsAbs(name)
	}
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			continue
		}
		p := filepath.Join(dir, name)
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			return p, true
		}
	}
	return "", false
}

// runnable reports whether p, a regular file the checker passed, has an
// execute bit: one without would be passed over by execvp for a later,
// unchecked directory.
func runnable(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0
}

// readShebang reads the #! line of the file at path (shebangLine).
func readShebang(path string) (interp string, args []string, has bool, err error) {
	f, err := os.Open(path) //nolint:gosec // a path the checker passed
	if err != nil {
		return "", nil, false, err
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, headMax)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return "", nil, false, err
	}
	interp, args, has = shebangLine(head[:n])
	return interp, args, has, nil
}

// shebangLine reads the interpreter's path from a file's first bytes the
// way the kernel does: after "#!" and blanks, up to the next blank,
// newline or NUL; args are the rest of the line, split at blanks (Linux
// hands them to the interpreter as one argument, macOS one by one; split,
// the command env would run is the first either way). has is false when
// the file starts without "#!" or names no interpreter (the kernel
// refuses to run it). An interpreter that runs to the end of headMax
// bytes may be cut off: interp is "" with has true.
func shebangLine(head []byte) (interp string, args []string, has bool) {
	if len(head) > headMax {
		head = head[:headMax]
	}
	rest, ok := bytes.CutPrefix(head, []byte("#!"))
	if !ok {
		return "", nil, false
	}
	rest = bytes.TrimLeft(rest, " \t")
	end := bytes.IndexAny(rest, " \t\n\x00")
	switch {
	case end == 0 || len(rest) == 0:
		return "", nil, false
	case end < 0 && len(head) == headMax:
		return "", nil, true
	case end < 0:
		end = len(rest)
	}
	line := rest[end:]
	if nl := bytes.IndexAny(line, "\n\x00"); nl >= 0 {
		line = line[:nl]
	}
	return string(rest[:end]), strings.Fields(string(line)), true
}
