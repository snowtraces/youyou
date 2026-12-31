//go:build windows

package cli

import (
	"os"

	"golang.org/x/sys/windows"
)

const attachParentProcess = 0xFFFFFFFF

var procAttachConsole = windows.NewLazySystemDLL("kernel32.dll").NewProc("AttachConsole")

// PrepareConsole lets the GUI-subsystem executable behave like a console tool
// when invoked from cmd/PowerShell. Redirected/piped stdout is left untouched so
// `YOUYOU.exe integrity > out.txt` and Start-Process redirection keep working.
func PrepareConsole() {
	if info, err := os.Stdout.Stat(); err == nil && info != nil {
		return
	}
	if ok, _, _ := procAttachConsole.Call(uintptr(attachParentProcess)); ok == 0 {
		return
	}
	if out, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
		os.Stdout = out
		os.Stderr = out
	}
	if in, err := os.OpenFile("CONIN$", os.O_RDONLY, 0); err == nil {
		os.Stdin = in
	}
}
