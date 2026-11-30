//go:build !windows

package pairing

import (
	"os"
	"syscall"
)

// consoleDevice is the device the logged-in user's session owns.
const consoleDevice = "/dev/console"

// ConsoleUserOrRoot admits root and the user who owns the console, that
// is the user logged in at the screen (plan R3).
func ConsoleUserOrRoot(uid uint32) bool {
	if uid == 0 {
		return true
	}
	owner, ok := ownerOf(consoleDevice)
	return ok && owner == uid
}

func ownerOf(path string) (uint32, bool) {
	fi, err := os.Stat(path)
	if err != nil {
		return 0, false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Uid, true
}
