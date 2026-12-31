//go:build windows

package external

import (
	"context"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

const (
	createNewProcessGroup = 0x00000200
	createNoWindow        = 0x08000000
)

// applyCommandLine installs a pre-built Windows command line. It is used for
// the cmd.exe fallback where argv escaping alone cannot express a command.
func applyCommandLine(cmd *exec.Cmd, cmdLine string) {
	if cmdLine == "" {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CmdLine = cmdLine
}

func prepareProcess(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= createNewProcessGroup | createNoWindow
}

// killProcessTree terminates the child and its descendants. taskkill /T walks
// the process tree; Process.Kill is the fallback for the direct child. Any
// failure is harmless because os/exec re-kills after WaitDelay as well.
func killProcessTree(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	killer := exec.CommandContext(ctx, "taskkill", "/PID", strconv.Itoa(cmd.Process.Pid), "/T", "/F")
	killer.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	_ = killer.Run()
	_ = cmd.Process.Kill()
	return nil
}
