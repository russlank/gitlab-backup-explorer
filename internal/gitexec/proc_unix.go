//go:build unix

package gitexec

import (
	"os/exec"
	"syscall"
)

// setProcessGroup starts git in its own process group and makes
// cancellation kill the whole group, so helpers git spawns (index-pack,
// pack-objects, aliases) stop too.
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
