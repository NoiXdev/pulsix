//go:build !darwin && !linux && !windows

package pairing

import (
	"errors"
	"net"
)

// peerUID cannot name the caller here, so every hand-off is refused.
func peerUID(*net.UnixConn) (uint32, error) {
	return 0, errors.New("peer credentials are not available on this system")
}
