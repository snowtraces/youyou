//go:build windows

package backend

import (
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modUser32   = windows.NewLazySystemDLL("user32.dll")
	modGDI32    = windows.NewLazySystemDLL("gdi32.dll")
	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")
	modShcore   = windows.NewLazySystemDLL("shcore.dll")
	modDwmAPI   = windows.NewLazySystemDLL("dwmapi.dll")
	modOle32    = windows.NewLazySystemDLL("ole32.dll")
	modOleAut32 = windows.NewLazySystemDLL("oleaut32.dll")

	procEnumWindows              = modUser32.NewProc("EnumWindows")
	procIsWindow                 = modUser32.NewProc("IsWindow")
	procIsWindowVisible          = modUser32.NewProc("IsWindowVisible")
	procIsIconic                 = modUser32.NewProc("IsIconic")
	procGetWindowTextW           = modUser32.NewProc("GetWindowTextW")
	procGetWindowTextLengthW     = modUser32.NewProc("GetWindowTextLengthW")
	procGetClassNameW            = modUser32.NewProc("GetClassNameW")
	procGetWindowRect            = modUser32.NewProc("GetWindowRect")
	procGetClientRect            = modUser32.NewProc("GetClientRect")
	procClientToScreen           = modUser32.NewProc("ClientToScreen")
	procGetWindowThreadProcessId = modUser32.NewProc("GetWindowThreadProcessId")
	procGetForegroundWindow      = modUser32.NewProc("GetForegroundWindow")
	procSetForegroundWindow      = modUser32.NewProc("SetForegroundWindow")
	procShowWindow               = modUser32.NewProc("ShowWindow")
	procGetDpiForWindow          = modUser32.NewProc("GetDpiForWindow")
	procGetWindow                = modUser32.NewProc("GetWindow")
	procGetSystemMetrics         = modUser32.NewProc("GetSystemMetrics")
	procGetDC                    = modUser32.NewProc("GetDC")
	procReleaseDC                = modUser32.NewProc("ReleaseDC")
	procPrintWindow              = modUser32.NewProc("PrintWindow")
	procPostMessageW             = modUser32.NewProc("PostMessageW")
	procSendInput                = modUser32.NewProc("SendInput")
	procDwmGetWindowAttribute    = modDwmAPI.NewProc("DwmGetWindowAttribute")
)

const (
	gwOwner             = 4
	swRestore           = 9
	dwmwaExtendedBounds = 9
	dwmwaCloaked        = 14

	smXVirtualScreen  = 76
	smYVirtualScreen  = 77
	smCXVirtualScreen = 78
	smCYVirtualScreen = 79
)

type winRect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type winPoint struct {
	X int32
	Y int32
}

func enumTopLevelWindows(filter WindowFilter) ([]WindowInfo, error) {
	fg, _, _ := procGetForegroundWindow.Call()
	var results []WindowInfo
	limit := filter.Limit
	if limit <= 0 {
		limit = 100
	}

	cb := syscall.NewCallback(func(hwnd uintptr, lparam uintptr) uintptr {
		if len(results) >= limit {
			return 0
		}
		if !isCandidateWindow(hwnd) {
			return 1
		}
		info, ok := inspectWindow(hwnd, fg)
		if !ok {
			return 1
		}
		if !MatchesFilter(info, filter) {
			return 1
		}
		results = append(results, info)
		return 1
	})

	ret, _, err := procEnumWindows.Call(cb, 0)
	if ret == 0 && len(results) == 0 && err != syscall.Errno(0) {
		return nil, fmt.Errorf("枚举窗口失败: %w", err)
	}
	return results, nil
}

func isCandidateWindow(hwnd uintptr) bool {
	if vis, _, _ := procIsWindowVisible.Call(hwnd); vis == 0 {
		return false
	}
	if owner, _, _ := procGetWindow.Call(hwnd, gwOwner); owner != 0 {
		return false
	}
	if isWindowCloaked(hwnd) {
		return false
	}
	if textLen, _, _ := procGetWindowTextLengthW.Call(hwnd); textLen == 0 {
		return false
	}
	return true
}

func isWindowCloaked(hwnd uintptr) bool {
	if procDwmGetWindowAttribute.Find() != nil {
		return false
	}
	var cloaked uint32
	hr, _, _ := procDwmGetWindowAttribute.Call(hwnd, dwmwaCloaked, uintptr(unsafe.Pointer(&cloaked)), unsafe.Sizeof(cloaked))
	return hr == 0 && cloaked != 0
}

func inspectWindow(hwnd uintptr, fg uintptr) (WindowInfo, bool) {
	if valid, _, _ := procIsWindow.Call(hwnd); valid == 0 {
		return WindowInfo{}, false
	}
	bounds := getWindowBounds(hwnd)
	if bounds.Width <= 0 || bounds.Height <= 0 {
		return WindowInfo{}, false
	}
	var pid uint32
	procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	procPath, procName, elevated := queryProcessInfo(pid)
	dpi := getWindowDPI(hwnd)
	iconic, _, _ := procIsIconic.Call(hwnd)
	return WindowInfo{
		HWND:        uint64(hwnd),
		PID:         pid,
		ProcessName: procName,
		ProcessPath: procPath,
		Title:       getWindowText(hwnd),
		ClassName:   getWindowClass(hwnd),
		Bounds:      bounds,
		DPI:         dpi,
		Scale:       float64(dpi) / 96.0,
		IsElevated:  elevated,
		IsMinimized: iconic != 0,
		IsActive:    hwnd == fg,
	}, true
}

func getWindowInfoByHWND(hwnd uint64) (WindowInfo, error) {
	if hwnd == 0 {
		return WindowInfo{}, ErrWindowNotFound
	}
	fg, _, _ := procGetForegroundWindow.Call()
	info, ok := inspectWindow(uintptr(hwnd), fg)
	if !ok {
		return WindowInfo{}, ErrWindowNotFound
	}
	return info, nil
}

func getWindowText(hwnd uintptr) string {
	length, _, _ := procGetWindowTextLengthW.Call(hwnd)
	if length == 0 {
		return ""
	}
	buf := make([]uint16, length+2)
	procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return windows.UTF16ToString(buf)
}

func getWindowClass(hwnd uintptr) string {
	buf := make([]uint16, 256)
	n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

func getWindowBounds(hwnd uintptr) Rect {
	var wr winRect
	if procDwmGetWindowAttribute.Find() == nil {
		if hr, _, _ := procDwmGetWindowAttribute.Call(hwnd, dwmwaExtendedBounds, uintptr(unsafe.Pointer(&wr)), unsafe.Sizeof(wr)); hr == 0 {
			return Rect{
				X:      int(wr.Left),
				Y:      int(wr.Top),
				Width:  int(wr.Right - wr.Left),
				Height: int(wr.Bottom - wr.Top),
			}
		}
	}
	procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&wr)))
	return Rect{
		X:      int(wr.Left),
		Y:      int(wr.Top),
		Width:  int(wr.Right - wr.Left),
		Height: int(wr.Bottom - wr.Top),
	}
}

func getWindowDPI(hwnd uintptr) uint32 {
	if procGetDpiForWindow.Find() == nil {
		if dpi, _, _ := procGetDpiForWindow.Call(hwnd); dpi > 0 {
			return uint32(dpi)
		}
	}
	return 96
}

func queryProcessInfo(pid uint32) (procPath, procName string, elevated bool) {
	if pid == 0 {
		return "", "", false
	}
	hProc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", "", false
	}
	defer windows.CloseHandle(hProc)

	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(hProc, 0, &buf[0], &size); err == nil && size > 0 {
		procPath = windows.UTF16ToString(buf[:size])
		procName = strings.ToLower(filepath.Base(procPath))
	}

	var token windows.Token
	if err := windows.OpenProcessToken(hProc, windows.TOKEN_QUERY, &token); err == nil {
		defer token.Close()
		var elev uint32
		var outLen uint32
		if err := windows.GetTokenInformation(token, windows.TokenElevation, (*byte)(unsafe.Pointer(&elev)), uint32(unsafe.Sizeof(elev)), &outLen); err == nil {
			elevated = elev != 0
		}
	}
	return procPath, procName, elevated
}

func activateWindowNative(hwnd uint64) error {
	h := uintptr(hwnd)
	if valid, _, _ := procIsWindow.Call(h); valid == 0 {
		return ErrWindowNotFound
	}
	if iconic, _, _ := procIsIconic.Call(h); iconic != 0 {
		procShowWindow.Call(h, swRestore)
	}
	if ret, _, _ := procSetForegroundWindow.Call(h); ret == 0 {
		return fmt.Errorf("无法将窗口 0x%x 置于前台（可能被系统前台锁定）", hwnd)
	}
	return nil
}

func virtualScreenBounds() Rect {
	x, _, _ := procGetSystemMetrics.Call(smXVirtualScreen)
	y, _, _ := procGetSystemMetrics.Call(smYVirtualScreen)
	w, _, _ := procGetSystemMetrics.Call(smCXVirtualScreen)
	h, _, _ := procGetSystemMetrics.Call(smCYVirtualScreen)
	return Rect{
		X:      int(int32(x)),
		Y:      int(int32(y)),
		Width:  int(int32(w)),
		Height: int(int32(h)),
	}
}
