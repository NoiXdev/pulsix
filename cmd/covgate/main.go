// Command covgate is the per-file coverage floor and global coverage
// ratchet of backlog 7.126; scripts/coverage-gate.sh (Go) and
// scripts/coverage-spa.sh (SPA) run it in CI. The logic and its tests live
// in internal/covgate.
package main

import (
	"os"

	"github.com/noixdev/pulsix/internal/covgate"
)

func main() {
	os.Exit(covgate.Main(os.Args[1:], os.Stdout, os.Stderr, os.Getenv))
}
