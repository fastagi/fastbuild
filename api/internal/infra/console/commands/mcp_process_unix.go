//go:build unix

package commands

import (
	"os/exec"
	"syscall"
)

// isolateProcessGroup puts the child in its own process group and kills the whole group on
// cancellation, so the tools a script starts stop with it.
func isolateProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
