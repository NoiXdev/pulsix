package smart

import (
	"errors"
	"fmt"
	"strings"

	"github.com/noixdev/pulsix/internal/agent/rootpath"
)

var errNotFound = errors.New("smartctl not found; install smartmontools")

// locator finds the smartctl binary. The agent runs it as root or SYSTEM,
// so the standard install locations — absolute paths only root can write —
// are tried before the agent's PATH, which is only the fallback, and on
// Windows is not used at all: a folder on the machine-wide PATH may be
// writable by users who are not administrators, and SYSTEM would run
// whatever they put there.
type locator struct {
	goos     string
	getenv   func(string) string
	lookPath func(string) (string, error) // exec.LookPath
	isAbs    func(string) bool            // filepath.IsAbs
	// safe vets a found smartctl before it is chosen (rootpath.Guard,
	// backlog 7.125): set when the agent runs as root, so a smartctl
	// that a user could replace (Homebrew's prefix on a Mac) is skipped.
	// nil accepts every path, as an agent that is not root always did.
	safe func(string) error
}

// candidates lists the standard install locations in the order they are
// tried: on a Mac first the agent's own helper directory
// (rootpath.DarwinHelperDir, root-only by the installer), then the
// distribution packages (/usr/sbin), a source build
// (/usr/local/sbin), Homebrew on Apple silicon and Intel Macs, MacPorts
// (root-owned /opt/local, so a root agent on a Mac can use it), and on
// Windows the installer's directory under %ProgramFiles%.
func (l locator) candidates() []string {
	if l.goos == "windows" {
		pf := l.getenv("ProgramFiles")
		if pf == "" {
			pf = `C:\Program Files`
		}
		return []string{strings.TrimRight(pf, `\`) + `\smartmontools\bin\smartctl.exe`}
	}
	var own []string
	if l.goos == "darwin" {
		own = []string{rootpath.DarwinHelperDir + "/smartctl"}
	}
	return append(own,
		"/usr/sbin/smartctl",
		"/usr/local/sbin/smartctl",
		"/opt/homebrew/sbin/smartctl",
		"/opt/homebrew/bin/smartctl",
		"/usr/local/bin/smartctl",
		"/opt/local/sbin/smartctl",
		"/opt/local/bin/smartctl",
	)
}

// find returns the smartctl to run: the first standard location that holds
// an executable, else (not on Windows) the one on PATH. lookPath checks an
// absolute candidate in place. Whatever is found must be an absolute path and, on
// Windows, an .exe — never a .bat, .cmd or .com that PATHEXT would also
// accept, which would run through the command interpreter. With safe set
// it must also pass safe; one that does not is passed over, and when no
// other is found the error names the first one refused and why.
func (l locator) find() (string, error) {
	names := l.candidates()
	if l.goos != "windows" {
		names = append(names, "smartctl")
	}
	var refused error
	for _, name := range names {
		p, err := l.lookPath(name)
		if err != nil || !l.acceptable(p) {
			continue
		}
		if l.safe != nil {
			if err := l.safe(p); err != nil {
				if refused == nil {
					refused = fmt.Errorf("smartctl at %s is not safe to run as root (%w); install it in a root-owned location", p, err)
				}
				continue
			}
		}
		return p, nil
	}
	if refused != nil {
		return "", refused
	}
	return "", errNotFound
}

func (l locator) acceptable(path string) bool {
	if !l.isAbs(path) {
		return false
	}
	return l.goos != "windows" || strings.HasSuffix(strings.ToLower(path), ".exe")
}
