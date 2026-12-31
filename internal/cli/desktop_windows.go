//go:build windows

package cli

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// DesktopChildEnv marks the detached desktop child. It is an implementation
// detail of the single console-subsystem executable, not a user option.
const DesktopChildEnv = "YOUYOU_DESKTOP_CHILD"

const (
	detachedProcess       = 0x00000008
	createNewProcessGroup = 0x00000200
)

var (
	kernel32DLL               = windows.NewLazySystemDLL("kernel32.dll")
	procGetConsoleProcessList = kernel32DLL.NewProc("GetConsoleProcessList")
	procFreeConsole           = kernel32DLL.NewProc("FreeConsole")
)

// PrepareDesktopLaunch keeps console-subsystem CLI commands synchronous while
// making the default desktop launch behave like a normal GUI app:
//   - launched from Explorer (exclusive console): detach/close the temporary
//     console and run the desktop in this process;
//   - launched from cmd/PowerShell (shared console): start a detached desktop
//     child and return so the shell prompt / exit code are not blocked;
//   - already the detached child: run desktop normally.
func PrepareDesktopLaunch() (childStarted bool, err error) {
	if os.Getenv(DesktopChildEnv) == "1" {
		return false, nil
	}
	count := consoleProcessCount()
	if count > 1 {
		exe, err := os.Executable()
		if err != nil {
			return false, fmt.Errorf("resolve executable for desktop launch: %w", err)
		}
		cmd := exec.Command(exe, "desktop")
		cmd.Env = environmentWithout(DesktopChildEnv)
		cmd.Env = append(cmd.Env, DesktopChildEnv+"=1")
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess | createNewProcessGroup}
		if err := cmd.Start(); err != nil {
			return false, fmt.Errorf("start detached desktop: %w", err)
		}
		_ = cmd.Process.Release()
		return true, nil
	}
	if count == 1 {
		// This console belongs only to us (Explorer double-click / shortcut).
		_, _, _ = procFreeConsole.Call()
	}
	return false, nil
}

func consoleProcessCount() int {
	var pids [8]uint32
	n, _, _ := procGetConsoleProcessList.Call(uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)))
	return int(n)
}

func environmentWithout(key string) []string {
	prefix := strings.ToUpper(key) + "="
	env := os.Environ()
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if strings.HasPrefix(strings.ToUpper(entry), prefix) {
			continue
		}
		out = append(out, entry)
	}
	return out
}
