//go:build windows

package voice

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// configureCommand hides the console window a command-line ASR tool would
// otherwise flash when spawned from the desktop app.
func configureCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
}
