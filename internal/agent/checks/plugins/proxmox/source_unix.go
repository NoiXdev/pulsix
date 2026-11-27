//go:build !windows

package proxmox

import (
	"os/exec"
	"syscall"
)

// ownGroup runs pvesh in a process group of its own and makes the
// deadline kill the whole group (fix round 1, M3): a backup listing runs
// proxmox-backup-client under pvesh, and killing pvesh alone would leave
// that child running against a dead server, one more every refresh.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
