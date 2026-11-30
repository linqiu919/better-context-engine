//go:build !windows

package gitsync

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// Git spawns remote-https and pack helpers. Cancelling only the top-level
// process leaves their connections and inherited output pipes alive.
func configureGitProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}
