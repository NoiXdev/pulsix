// Package rootpath tells whether a binary sits where only root can change
// it; on Windows the agent's install protects its own directory instead,
// so nothing is reported.
package rootpath

import "errors"

// ErrNotRootOnly: someone besides root could replace the binary.
var ErrNotRootOnly = errors.New("not a root-only path")

// Check is not available on Windows.
func Check(string) error { return errors.New("not available on Windows") }
