// Command machosigcheck proves that a signed macOS agent binary is the
// unsigned build next to it plus an embedded code signature (backlog
// 3.48). scripts/agent-prebuilt.sh runs it on Linux, in the manager image
// build and in release-agents.yml, before a signed file replaces the
// binary built there. The checks are internal/agentdist/machosig's.
//
// Usage: machosigcheck [-team ID] [-allow-adhoc] <signed> <unsigned>
// Exit 0 when the file passes, 1 when it does not, 2 on a usage error.
// -allow-adhoc exists for tests and local experiments only: a release
// never passes it.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/noixdev/pulsix/internal/agentdist/machosig"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stderr))
}

func run(args []string, out io.Writer) int {
	fs := flag.NewFlagSet("machosigcheck", flag.ContinueOnError)
	fs.SetOutput(out)
	var opts machosig.Options
	fs.StringVar(&opts.TeamID, "team", "", "required team identifier of the signature")
	fs.BoolVar(&opts.AllowAdhoc, "allow-adhoc", false, "accept ad-hoc signatures (tests only)")
	usage := func() int {
		_, _ = fmt.Fprintln(out, "usage: machosigcheck [-team ID] [-allow-adhoc] <signed> <unsigned>")
		return 2
	}
	if err := fs.Parse(args); err != nil {
		return usage()
	}
	if fs.NArg() != 2 {
		return usage()
	}
	signedPath, unsignedPath := fs.Arg(0), fs.Arg(1)
	signed, err := os.ReadFile(signedPath)
	if err != nil {
		_, _ = fmt.Fprintf(out, "machosigcheck: %v\n", err)
		return 1
	}
	unsigned, err := os.ReadFile(unsignedPath)
	if err != nil {
		_, _ = fmt.Fprintf(out, "machosigcheck: %v\n", err)
		return 1
	}
	if err := machosig.Verify(signed, unsigned, opts); err != nil {
		_, _ = fmt.Fprintf(out, "machosigcheck: %s: %v\n", signedPath, err)
		return 1
	}
	_, _ = fmt.Fprintf(out, "machosigcheck: %s is the unsigned build plus a signature\n", signedPath)
	return 0
}
