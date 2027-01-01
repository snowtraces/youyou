//go:build windows

package shell

import (
	"context"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

const createNoWindow = 0x08000000

const processWaitDelay = 5 * time.Second

func hideConsoleWindow(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= createNoWindow
}

// configureProcessTree hides child console windows and ensures cancellation or
// timeout terminates the entire child process tree rather than only the shell
// wrapper, while bounding pipe drain time via WaitDelay.
func configureProcessTree(cmd *exec.Cmd) {
	hideConsoleWindow(cmd)
	cmd.WaitDelay = processWaitDelay
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		pid := cmd.Process.Pid
		killCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		tk := exec.CommandContext(killCtx, "taskkill.exe", "/T", "/F", "/PID", strconv.Itoa(pid))
		hideConsoleWindow(tk)
		if err := tk.Run(); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
}
