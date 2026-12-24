//go:build unix

package upgrade

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

const processGroups = true

// isolateGroup 讓命令自成程序群組，取消時通知整個群組結束。
func isolateGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}

// killGroup 強制結束群組內剩餘的程序。
func killGroup(cmd *exec.Cmd) { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
