//go:build windows

package shell

import (
	"os/exec"
	"testing"
)

func TestHideConsoleWindowConfiguresChildProcess(t *testing.T) {
	cmd := exec.Command("powershell.exe", "-NoProfile")
	hideConsoleWindow(cmd)
	if cmd.SysProcAttr == nil {
		t.Fatal("SysProcAttr was not configured")
	}
	if !cmd.SysProcAttr.HideWindow || cmd.SysProcAttr.CreationFlags&createNoWindow == 0 {
		t.Fatalf("child shell would create a visible console: %+v", cmd.SysProcAttr)
	}
}
