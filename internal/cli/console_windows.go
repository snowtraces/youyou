//go:build windows

package cli

import (
	"os"

	"golang.org/x/sys/windows"
)

const attachParentProcess = 0xFFFFFFFF

var procAttachConsole = windows.NewLazySystemDLL("kernel32.dll").NewProc("AttachConsole")

// PrepareConsole lets the GUI-subsystem executable behave like a console tool
// when invoked from cmd/PowerShell. Inherited pipes/files are left untouched so
// `YOUYOU.exe version | Out-String` and `YOUYOU.exe integrity > out.txt` keep
// working. Only an interactive launch with no usable standard handles attaches
// to the parent's console.
func PrepareConsole() {
	if stdHandleUsable(windows.STD_OUTPUT_HANDLE) || stdHandleUsable(windows.STD_ERROR_HANDLE) {
		return
	}
	if ok, _, _ := procAttachConsole.Call(uintptr(attachParentProcess)); ok == 0 {
		return
	}
	if handle, err := windows.GetStdHandle(windows.STD_OUTPUT_HANDLE); err == nil && handle != 0 && handle != windows.InvalidHandle {
		os.Stdout = os.NewFile(uintptr(handle), "/dev/stdout")
	}
	if handle, err := windows.GetStdHandle(windows.STD_ERROR_HANDLE); err == nil && handle != 0 && handle != windows.InvalidHandle {
		os.Stderr = os.NewFile(uintptr(handle), "/dev/stderr")
	}
	if handle, err := windows.GetStdHandle(windows.STD_INPUT_HANDLE); err == nil && handle != 0 && handle != windows.InvalidHandle {
		os.Stdin = os.NewFile(uintptr(handle), "/dev/stdin")
	}
}

func stdHandleUsable(which uint32) bool {
	handle, err := windows.GetStdHandle(which)
	return err == nil && handle != 0 && handle != windows.InvalidHandle
}
