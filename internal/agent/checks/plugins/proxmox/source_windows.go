//go:build windows

package proxmox

import "os/exec"

// ownGroup does nothing on Windows, where no Proxmox VE node runs.
func ownGroup(*exec.Cmd) {}
