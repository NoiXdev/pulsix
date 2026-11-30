// Command pkgcheck checks the macOS package against the darwin agents
// before the manager image embeds it (backlog 3.137c, R14):
// scripts/agent-prebuilt.sh runs it in the manager image build and in
// release-agents.yml after the signed agents were swapped in. The checks
// are internal/agentdist/pkgcheck's.
//
// Usage: pkgcheck -team ID [-require-signed] [-valid-now] <package> <agent>...
//
// -valid-now requires the signing certificate to be valid now (a fresh
// release); without it the chain is judged as of the certificate's issue
// (a backfill of an older release).
//
// Each <agent> is a file whose base name the package's scripts must carry
// with exactly its bytes. Exit 0 when the package passes and is signed, 3
// when it passes unsigned (a dry run without credentials; never embedded),
// 1 when it does not pass, 2 on a usage error.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/noixdev/pulsix/internal/agentdist/pkgcheck"
)

// exitUnsigned is a package that passes but carries no signature.
const exitUnsigned = 3

func main() {
	os.Exit(run(os.Args[1:], os.Stderr))
}

func run(args []string, out io.Writer) int {
	fs := flag.NewFlagSet("pkgcheck", flag.ContinueOnError)
	fs.SetOutput(out)
	var p pkgcheck.Policy
	fs.StringVar(&p.Team, "team", "", "required Apple team of the Installer certificate")
	fs.BoolVar(&p.RequireSigned, "require-signed", false, "refuse an unsigned package")
	fs.BoolVar(&p.ValidNow, "valid-now", false, "require the signing certificate to be valid now")
	usage := func() int {
		_, _ = fmt.Fprintln(out, "usage: pkgcheck -team ID [-require-signed] [-valid-now] <package> <agent>...")
		return 2
	}
	if err := fs.Parse(args); err != nil || fs.NArg() < 2 || p.Team == "" {
		return usage()
	}
	pkgPath := fs.Arg(0)
	pkg, err := os.ReadFile(pkgPath)
	if err != nil {
		_, _ = fmt.Fprintf(out, "pkgcheck: %v\n", err)
		return 1
	}
	agents := map[string][]byte{}
	for _, a := range fs.Args()[1:] {
		b, err := os.ReadFile(a)
		if err != nil {
			_, _ = fmt.Fprintf(out, "pkgcheck: %v\n", err)
			return 1
		}
		agents[filepath.Base(a)] = b
	}
	signed, err := pkgcheck.Verify(pkg, agents, p)
	if err != nil {
		_, _ = fmt.Fprintf(out, "pkgcheck: %s: %v\n", pkgPath, err)
		return 1
	}
	if !signed {
		_, _ = fmt.Fprintf(out, "pkgcheck: %s carries these agents but is not signed\n", pkgPath)
		return exitUnsigned
	}
	_, _ = fmt.Fprintf(out, "pkgcheck: %s carries these agents and is signed by team %s\n", pkgPath, p.Team)
	return 0
}
