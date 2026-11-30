package script

import (
	"os"
	"testing"
)

// TestNewGuardsAsRoot: the PATH filter, the interpreter checks and the
// command PATH env is resolved on are wired exactly when the agent runs
// as root; the command PATH is the one runs get.
func TestNewGuardsAsRoot(t *testing.T) {
	p := New().(*scriptPlugin)
	r, ok := p.run.(execRunner)
	root := os.Geteuid() == 0
	if !ok || (r.safeDir != nil) != root || p.interpreters != root || p.commandPath == nil {
		t.Fatalf("New: runner %T guard %v, interpreters %v, command PATH %v as euid %d",
			p.run, ok && r.safeDir != nil, p.interpreters, p.commandPath != nil, os.Geteuid())
	}
	if !root && p.commandPath() != unixPath {
		t.Fatalf("not root: command PATH %q, want %q", p.commandPath(), unixPath)
	}
}
