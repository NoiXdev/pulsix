package script

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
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
)

// checkInterpreters checks the #! interpreter of prog, a program that
// passed the checker, and that interpreter's own, up to maxInterpreters,
// with the same checker (backlog 7.125). The kernel runs the interpreter
// as root, and the program's directory being safe says nothing about the
// interpreter's: a script that starts with #!/opt/homebrew/bin/bash runs a
// file its Homebrew user may replace. The #! line itself cannot change
// before the run: the file holding it passed the checker. #!/usr/bin/env
// passes on env; what env then finds is left to the PATH (commandEnv).
// It returns why the program is refused, or "".
func (p *scriptPlugin) checkInterpreters(prog string) string {
	file := prog
	for depth := 0; ; depth++ {
		interp, has, err := readShebang(file)
		switch {
		case err != nil:
			return prog + ": " + textUncheckedInterpreter
		case !has:
			return ""
		case interp == "":
			return prog + ": its #! line is too long to check"
		case depth == maxInterpreters:
			return prog + ": more than " + strconv.Itoa(maxInterpreters) + " interpreters"
		case !filepath.IsAbs(interp):
			return prog + ": interpreter " + interp + " is not an absolute path"
		}
		if err := p.check.Check(interp, formExact); err != nil {
			if reason, ok := refusalReason(err); ok {
				return prog + ": interpreter " + interp + ": " + reason
			}
			if errors.Is(err, errNotFile) {
				return prog + ": interpreter " + interp + ": " + errNotFile.Error()
			}
			return prog + ": " + textUncheckedInterpreter
		}
		file = interp
	}
}

// readShebang reads the #! line of the file at path (shebang).
func readShebang(path string) (interp string, has bool, err error) {
	f, err := os.Open(path) //nolint:gosec // a path the checker passed
	if err != nil {
		return "", false, err
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, headMax)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return "", false, err
	}
	interp, has = shebang(head[:n])
	return interp, has, nil
}

// shebang reads the interpreter's path from a file's first bytes the way
// the kernel does: after "#!" and blanks, up to the next blank, newline
// or NUL. has is false when the file starts without "#!" or names no
// interpreter (the kernel refuses to run it). An interpreter that runs to
// the end of headMax bytes may be cut off: interp is "" with has true.
func shebang(head []byte) (interp string, has bool) {
	if len(head) > headMax {
		head = head[:headMax]
	}
	rest, ok := bytes.CutPrefix(head, []byte("#!"))
	if !ok {
		return "", false
	}
	rest = bytes.TrimLeft(rest, " \t")
	end := bytes.IndexAny(rest, " \t\n\x00")
	switch {
	case end == 0 || len(rest) == 0:
		return "", false
	case end < 0 && len(head) == headMax:
		return "", true
	case end < 0:
		end = len(rest)
	}
	return string(rest[:end]), true
}
