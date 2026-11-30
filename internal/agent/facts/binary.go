package facts

import (
	"errors"
	"os"

	"github.com/noixdev/pulsix/internal/agent/rootpath"
)

// defaultBinaryRootOnly is the executable path check for goos: on darwin
// it checks the running binary with rootpath.Check (the one root-only walk
// the agent's helpers are held to as well, backlog 7.125: links are
// followed and judged, and a file system a user mounted is refused),
// elsewhere it is off.
func defaultBinaryRootOnly(goos string) func() (bool, error) {
	if goos != "darwin" {
		return nil
	}
	return func() (bool, error) { return binaryRootOnly(os.Executable) }
}

// binaryRootOnly checks the path executable names.
func binaryRootOnly(executable func() (string, error)) (bool, error) {
	path, err := executable()
	if err != nil {
		return false, err
	}
	switch err := rootpath.Check(path); {
	case err == nil:
		return true, nil
	case errors.Is(err, rootpath.ErrUnsafe):
		return false, nil
	default:
		return false, err
	}
}
